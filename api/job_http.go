package api

import (
	"context"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"slices"
	"strings"

	"go.laravel.com/db"
	"go.laravel.com/web"

	"github.com/gratiflow/flint-go/internal/laravelmodel"
	"github.com/gratiflow/flint-go/resource"
)

func (e endpoint) starter() (Endpoint, error) {
	for _, ep := range e.publication.Endpoints {
		if ep.Kind == JobStart && ep.Key == e.ext.Key {
			return ep, nil
		}
	}
	return Endpoint{}, errors.New("missing matching job-start declaration")
}

func (e endpoint) validateJob() error {
	if e.jobs == nil || e.jobs.Store == nil || e.jobs.Restore == nil || !validRef(e.jobs.Version) {
		return errors.New("jobs require a store, a live resolver and a version")
	}
	d := e.model.Definition()
	if !d.Versioned || d.Snapshot {
		return errors.New("jobs require a revision column")
	}
	start, err := e.starter()
	if err != nil {
		return err
	}
	if slices.Contains(e.publication.Guest, e.operation) && !slices.Contains(e.publication.Guest, start.Operation()) {
		return errors.New("guest access requires a guest job-start declaration")
	}
	for _, key := range e.ext.Fields {
		if !slices.Contains(start.Fields, key) {
			return errors.New("job result exceeds job-start fields")
		}
	}
	if e.ext.Kind == JobStart {
		_, err = e.detailPlan()
	}
	return err
}

type jobReceipt struct {
	ID     string `json:"id"`
	Status string `json:"status"`
}

func validJobID(id string) bool {
	if len(id) != 32 || strings.ToLower(id) != id {
		return false
	}
	_, err := hex.DecodeString(id)
	return err == nil
}

func (e endpoint) runJob(r *web.Request) (result, error) {
	owner, err := e.owner(r)
	if err != nil {
		return result{}, err
	}
	if e.ext.Kind == JobStart {
		return e.enqueue(r, owner)
	}
	id := r.PathValue("job")
	if !validJobID(id) || r.URL.RawQuery != "" {
		return result{}, resource.ErrInvalidQuery
	}
	job, err := e.jobs.Store.Get(r.Context(), id)
	if err != nil {
		return result{}, err
	}
	if id != job.ID || owner != job.Owner || job.RecordID != r.PathValue("id") || !e.matchesJob(job) {
		return result{}, resource.ErrNotFound
	}
	current, err := e.authorizeRetrieval(r.Context(), job)
	if err != nil {
		return result{}, err
	}
	if e.ext.Kind == JobStatus {
		return result{status: http.StatusOK, body: jobReceipt{ID: id, Status: job.Status}}, nil
	}
	return e.jobResult(job, current)
}

func (e endpoint) matchesJob(job Job) bool {
	return e.jobs != nil && job.Publication == e.publication.Name && job.Resource == e.publication.Resource &&
		job.Key == e.ext.Key && job.Version == e.jobs.Version
}

func (e endpoint) enqueue(r *web.Request, owner JobOwner) (result, error) {
	var in struct {
		Revision string `json:"revision"`
	}
	if err := input(r, &in); err != nil {
		return result{}, err
	}
	revision, err := precondition(r, in.Revision)
	if err != nil || revision == "" {
		return result{}, resource.ErrInvalidQuery
	}
	ctx := r.Context()
	if db.InTransaction(ctx) {
		return result{}, resource.ErrForbidden
	}
	job := Job{
		Options: e.jobs.options(e.ext.Queue),
		Status:  JobQueued, Version: e.jobs.Version, Publication: e.publication.Name, Resource: e.publication.Resource,
		Key: e.ext.Key, RecordID: r.PathValue("id"), Revision: revision, Owner: owner,
	}
	current, err := e.jobRecord(ctx, job)
	if err != nil {
		return result{}, err
	}
	for key := range current.Values {
		job.Fields = append(job.Fields, key)
	}
	slices.Sort(job.Fields)
	job.InputDigest, err = e.inputDigest(ctx, current)
	if err != nil {
		return result{}, err
	}
	if err = e.jobs.checkQueue(ctx); err != nil {
		return result{}, err
	}
	var nonce [16]byte
	if _, err = rand.Read(nonce[:]); err != nil {
		return result{}, err
	}
	job.ID = hex.EncodeToString(nonce[:])
	if err = e.jobs.Store.Add(ctx, job); err != nil {
		return result{}, err
	}
	// The durable row is authoritative even when dispatch lost its response.
	// Return its receipt so the caller can poll without duplicating the command.
	_ = e.jobs.dispatch(ctx, job.ID, job.Options)
	return result{status: http.StatusAccepted, body: jobReceipt{ID: job.ID, Status: JobQueued}}, nil
}

func (e endpoint) jobRecord(ctx context.Context, job Job) (Record, error) {
	plan, err := e.detailPlan()
	if err != nil {
		return Record{}, resource.ErrForbidden
	}
	row, revision, err := laravelmodel.ReadVersion(ctx, plan, job.RecordID)
	if err != nil {
		return Record{}, err
	}
	if revision != job.Revision {
		return Record{}, &resource.ConflictError{}
	}
	if len(row) == 0 {
		return Record{}, resource.ErrForbidden
	}
	return Record{ID: job.RecordID, Revision: revision, Values: row, JobID: job.ID}, nil
}

// Recheck the original capability independently from status and result.
// A derived value can depend on every input, so losing any input denies it.
func (e endpoint) authorizeRetrieval(ctx context.Context, job Job) (Record, error) {
	start, err := e.starter()
	if err != nil {
		return Record{}, resource.ErrForbidden
	}
	e.operation, e.ext = start.Operation(), start
	// Status/result decisions may only cover their own operation. Reapply
	// start restrictions from the published ceiling with the same visitor.
	e.publication.Guest = e.declaredGuest
	requireGrant, err := e.liveSettings(ctx)
	if err != nil {
		return Record{}, err
	}
	if current, ok := Current(ctx); ok {
		if err = e.credentialPolicy(ctx, current, requireGrant); err != nil {
			return Record{}, err
		}
	} else if !slices.Contains(e.publication.Guest, e.operation) {
		return Record{}, resource.ErrForbidden
	}
	// Reapply job-start even when the caller retained status or result.
	ctx, e, err = e.authorize(ctx)
	if err != nil {
		return Record{}, err
	}
	return e.savedRecord(ctx, job)
}

func (e endpoint) savedRecord(ctx context.Context, job Job) (Record, error) {
	if len(job.Fields) == 0 || !validJobID(job.ID) {
		return Record{}, resource.ErrForbidden
	}
	for _, k := range job.Fields {
		if !slices.Contains(e.ext.Fields, k) {
			return Record{}, resource.ErrForbidden
		}
	}
	e.ext.Fields = job.Fields
	current, err := e.jobRecord(ctx, job)
	if err != nil {
		return Record{}, err
	}
	for _, k := range job.Fields {
		if _, ok := current.Values[k]; !ok {
			return Record{}, resource.ErrForbidden
		}
	}
	digest, err := e.inputDigest(ctx, current)
	if err != nil {
		return Record{}, err
	}
	if digest != job.InputDigest {
		return Record{}, &resource.ConflictError{}
	}
	return current, nil
}

// A replacement row may start at the same revision. Compare the actual
// projection, plus a host generation when IDs can be recycled across tenants.
func (e endpoint) inputDigest(ctx context.Context, row Record) (string, error) {
	var binding string
	if e.jobs.Binding != nil {
		value, err := e.jobs.Binding(ctx, e.publication.Resource, row.ID)
		if err != nil {
			return "", err
		}
		if !validRef(value) {
			return "", resource.ErrForbidden
		}
		binding = value
	}
	b, err := json.Marshal([]any{binding, row.Values})
	if err != nil {
		return "", err
	}
	digest := sha256.Sum256(b)
	return hex.EncodeToString(digest[:]), nil
}

func (e endpoint) jobResult(job Job, current Record) (result, error) {
	if job.Status != JobSucceeded {
		return result{}, &resource.ConflictError{}
	}
	var values map[string]json.RawMessage
	if len(job.Result) > jobResultLimit || json.Unmarshal(job.Result, &values) != nil {
		return result{}, resource.ErrForbidden
	}
	out := make(map[string]json.RawMessage)
	for k, v := range values {
		if _, ok := current.Values[k]; ok && slices.Contains(e.ext.Fields, k) {
			out[k] = v
		}
	}
	if len(out) == 0 {
		return result{}, resource.ErrForbidden
	}
	return result{status: http.StatusOK, body: map[string]any{"data": out, "revision": current.Revision}}, nil
}
