package laravelmodel

import (
	"context"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"strings"

	"go.laravel.com/crypt"

	"github.com/gratiflow/flint-go/internal/batchconfirm"
	"github.com/gratiflow/flint-go/resource"
)

// Carry only validated membership inputs, never a cursor, URL or browser total.
type collectionList struct {
	Applied string            `json:"applied"`
	Binding string            `json:"binding"`
	Filters map[string]string `json:"filters"`
	Sort    resource.Sort     `json:"sort"`
}

type collectionProof struct {
	Inputs  string `json:"inputs"`
	Rows    string `json:"rows"`
	Version string `json:"version"`
	Attempt string `json:"attempt"`
	Expires int64  `json:"expires"`
}

func sealCommand(ctx context.Context, payload any) (string, error) {
	data, err := json.Marshal(payload)
	if err != nil {
		return "", err
	}
	return crypt.EncryptString(ctx, string(data))
}

func openCommand(ctx context.Context, token string, dst any) error {
	enc, err := crypt.From(ctx)
	if err != nil {
		return err
	}
	raw, err := enc.DecryptString(token)
	if err != nil || json.Unmarshal([]byte(raw), dst) != nil {
		return ErrPlanChanged
	}
	return nil
}

func (s *store[T]) collectionBinding(ctx context.Context, base, key string) (string, error) {
	var scope string
	if s.options.SelectionScope != nil {
		var err error
		scope, err = s.options.SelectionScope(ctx)
		if err != nil {
			return "", err
		}
		if strings.TrimSpace(scope) == "" {
			return "", resource.ErrForbidden
		}
	}
	parts := []string{base, s.descriptor.Key, key, scope}
	if s.widget != nil {
		parts = append(parts, s.widget.identity)
	}
	target, err := json.Marshal(parts)
	if err != nil {
		return "", err
	}
	binding, err := batchconfirm.CollectionBinding(ctx, string(target))
	if err != nil {
		return "", resource.ErrForbidden
	}
	return binding, nil
}

func (s *store[T]) BindCollectionAction(ctx context.Context, base string, a *CollectionActionInfo, q resource.Query) error {
	binding, err := s.collectionBinding(ctx, base, a.Key)
	if err != nil {
		return err
	}
	a.AttemptScope = binding
	if len(a.Selection) == 0 {
		return nil
	}
	list, err := s.collectionListFor(ctx, q)
	if err != nil {
		return err
	}
	list.Binding = binding
	a.Context, err = sealCommand(ctx, list)
	return err
}

func (s *store[T]) collectionListFor(ctx context.Context, q resource.Query) (collectionList, error) {
	fp, err := s.schemaFieldPolicy(ctx)
	if err != nil {
		return collectionList{}, err
	}
	if err = s.validateListQueryFor(q, fp); err != nil {
		return collectionList{}, err
	}
	filters, trash, err := s.trashFilter(q.Filters)
	if err != nil {
		return collectionList{}, err
	}
	effective, err := s.effectiveFiltersFor(filters, fp)
	if err != nil {
		return collectionList{}, err
	}
	applied, err := s.appliedConditions(effective, trash, fp)
	return collectionList{Filters: q.Filters, Sort: q.Sort, Applied: applied}, err
}

// Defaults and the columns searched can change while the page is open,
// even if no user-supplied query parameter changes.
func (s *store[T]) appliedConditions(
	effective map[string]string, trash resource.TrashedMode, fp resolvedFieldPolicy,
) (string, error) {
	var columns []string
	for _, filter := range s.filters {
		if effective[filter.descriptor.Key] == "" {
			continue
		}
		for _, field := range filter.searchFields {
			if fp.canRead(field.field) {
				columns = append(columns, field.field.Key)
			}
		}
	}
	return commandDigest(effective, trash, columns)
}

// Normalize the form and explicit references before comparing plan and apply.
// Check the actual selection digest separately, after receipt lookup.
func commandDigest(parts ...any) (string, error) {
	data, err := json.Marshal(parts)
	if err != nil {
		return "", err
	}
	sum := sha256.Sum256(data)
	return hex.EncodeToString(sum[:]), nil
}

func (s *store[T]) commandQuery(ctx context.Context, binding string, sel *CommandSelection) (collectionList, error) {
	if sel == nil {
		return collectionList{}, nil
	}
	var list collectionList
	if err := openCommand(ctx, sel.Context, &list); err != nil {
		return collectionList{}, err
	}
	if list.Binding != binding || list.Applied == "" {
		return collectionList{}, ErrPlanChanged
	}
	q := resource.Query{Filters: list.Filters, Sort: list.Sort}
	return list, s.ValidateListQueryFor(ctx, q)
}

func (c CollectionCommand) verifyPlan(ctx context.Context, inputs string) (collectionProof, error) {
	if c.Confirmation == "" {
		return collectionProof{Inputs: inputs}, nil
	}
	var proof collectionProof
	if err := openCommand(ctx, c.Confirmation, &proof); err != nil {
		return proof, err
	}
	if proof.Inputs != inputs || proof.Attempt != c.RequestID || proof.Version == "" {
		return proof, ErrPlanChanged
	}
	return proof, nil
}
