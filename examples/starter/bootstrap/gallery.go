package bootstrap

import (
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"regexp"
	"strings"
	"sync"

	"go.laravel.com/web"

	"github.com/gratiflow/flint-go"
	"github.com/gratiflow/flint-go/resource/fields"
)

const (
	galleryPath    = "/ui-gallery"
	galleryGridKey = "sample-stock"
	choicesKey     = "choices"
)

// Fixed public examples let the gallery use the actual editor without
// granting read or write access to a resource.
func gallerySlug() map[string]any {
	field := fields.Slug("slug", "Slug", fields.Editable(),
		fields.SlugFrom("title", "uid", "code"), fields.SlugPrefix("/products/"))
	return map[string]any{
		"field": field,
		"sources": []flint.Field{
			fields.Text("title", "Title", fields.Labels(map[string]string{"ru": "Название"})),
			fields.Text("uid", "UID"),
			fields.Text("code", "Code", fields.Labels(map[string]string{"ru": "Код"})),
		},
		choicesKey: map[string]string{
			"title": field.Slug.Suggest("Desk Lamp"),
			"uid":   field.Slug.Suggest("1248"),
			"code":  field.Slug.Suggest("LMP-84"),
		},
	}
}

// The stock calculator only changes the sample table in this browser.
// Each module keeps its own short-lived receipts, isolated from the catalogue.
func demoGallery() flint.Module {
	const id = "starter.ui-gallery"
	stock := &galleryStockState{}
	_, _ = rand.Read(stock.key[:])
	route := flint.Route{Method: http.MethodGet, Path: galleryPath, Page: "Flint/UIGallery"}
	return flint.Module{
		ID: id,
		Share: func(r *web.Request, state *flint.PanelState) error {
			if state.Destination == id {
				state.Props["galleryGridKey"] = galleryGridKey
				state.Props["gallerySlug"] = gallerySlug()
				state.Props["gallerySearch"] = flint.PanelURL(r, galleryPath+"/choices")
				state.Props["galleryCommand"] = map[string]string{
					"preview": flint.PanelMutationURL(r, galleryPath+"/stock/preview"),
					"apply":   flint.PanelMutationURL(r, galleryPath+"/stock/apply"),
					"lookup":  flint.PanelURL(r, galleryPath+"/stock/lookup"),
				}
			}
			return nil
		},
		Routes: []flint.Route{
			route.WithNavigation(flint.Navigation{
				ID: id, Title: "Component gallery", Titles: map[string]string{"ru": "Галерея компонентов"}, Order: 950,
			}),
			flint.Get(galleryPath+"/choices", galleryChoices),
			flint.Post(galleryPath+"/stock/preview", stock.preview),
			flint.Post(galleryPath+"/stock/apply", stock.apply),
			flint.Get(galleryPath+"/stock/lookup", stock.lookup),
		},
	}
}

// The search example has no access to the host's product catalog.
func galleryChoices(r *web.Request) *web.Response {
	term := strings.ToLower(strings.TrimSpace(r.URL.Query().Get("q")))
	items := make([]map[string]string, 0, 3)
	for _, label := range []string{"LT-002", "NB-018", "DM-105"} {
		if term != "" && strings.Contains(strings.ToLower(label), term) {
			items = append(items, map[string]string{"value": label, "label": label})
		}
	}
	return web.JSON(map[string]any{choicesKey: items})
}

var galleryRequestID = regexp.MustCompile("^[0-9a-f]{32}$")

const galleryCurrentStock = 24

type galleryStockState struct {
	key [32]byte

	mu       sync.Mutex
	receipts [64]galleryStockCommand
	next     int
}

type galleryStockCommand struct {
	actor     flint.Principal
	Quantity  int    `json:"quantity"`
	Version   string `json:"version"`
	RequestID string `json:"requestId"`
}

func readGalleryStock(r *web.Request) (galleryStockCommand, *web.Response) {
	actor, ok := flint.PrincipalFrom(r.Context())
	if !ok {
		return galleryStockCommand{}, web.Abort(http.StatusForbidden)
	}
	input := galleryStockCommand{actor: actor}
	decoder := json.NewDecoder(http.MaxBytesReader(nil, r.Body, 2048))
	decoder.DisallowUnknownFields()
	if decoder.Decode(&input) != nil || decoder.Decode(new(any)) != io.EOF {
		return input, web.Abort(http.StatusBadRequest)
	}
	if input.Quantity < 1 || input.Quantity > 100 {
		return input, web.JSON(map[string]any{"errors": map[string]string{demoQuantityKey: "Enter a quantity from 1 to 100."}}).
			WithStatus(http.StatusUnprocessableEntity)
	}
	return input, nil
}

func (s *galleryStockState) version(input galleryStockCommand) string {
	mac := hmac.New(sha256.New, s.key[:])
	_, _ = fmt.Fprintf(mac, "%q|%q|%d|%d", input.actor.Namespace, input.actor.Subject, galleryCurrentStock, input.Quantity)
	return "v1:" + hex.EncodeToString(mac.Sum(nil)[:16])
}

func (s *galleryStockState) preview(r *web.Request) *web.Response {
	input, failure := readGalleryStock(r)
	if failure != nil {
		return failure
	}
	return web.JSON(map[string]string{
		"version": s.version(input),
		"summary": fmt.Sprintf("LT-002 · %d → %d", galleryCurrentStock, input.Quantity),
	})
}

func (s *galleryStockState) apply(r *web.Request) *web.Response {
	input, failure := readGalleryStock(r)
	if failure != nil {
		return failure
	}
	if !galleryRequestID.MatchString(input.RequestID) {
		return web.Abort(http.StatusBadRequest)
	}
	if !hmac.Equal([]byte(input.Version), []byte(s.version(input))) || !s.commit(input) {
		return web.JSON(map[string]bool{"applied": false}).WithStatus(http.StatusConflict)
	}
	return web.JSON(map[string]any{"applied": true, demoQuantityKey: input.Quantity})
}

func (s *galleryStockState) commit(input galleryStockCommand) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if previous, ok := s.findLocked(input.RequestID); ok {
		return previous == input
	}
	s.receipts[s.next] = input
	s.next = (s.next + 1) % len(s.receipts)
	return true
}

func (s *galleryStockState) findLocked(id string) (galleryStockCommand, bool) {
	for _, entry := range s.receipts {
		if entry.RequestID == id {
			return entry, true
		}
	}
	return galleryStockCommand{}, false
}

func (s *galleryStockState) lookup(r *web.Request) *web.Response {
	type result struct {
		Status   string `json:"status"`
		Quantity int    `json:"quantity,omitempty"`
	}
	actor, ok := flint.PrincipalFrom(r.Context())
	if !ok {
		return web.Abort(http.StatusForbidden)
	}
	query := r.URL.Query()
	id, version := query.Get("requestId"), query.Get("version")
	if !galleryRequestID.MatchString(id) || strings.TrimSpace(version) == "" {
		return web.Abort(http.StatusBadRequest)
	}
	s.mu.Lock()
	entry, found := s.findLocked(id)
	s.mu.Unlock()
	switch {
	case !found:
		// An evicted receipt or a restart cannot prove non-execution.
		return web.JSON(result{Status: "unknown"})
	case entry.actor != actor:
		return web.Abort(http.StatusForbidden)
	case !hmac.Equal([]byte(entry.Version), []byte(version)):
		return web.Abort(http.StatusConflict)
	default:
		return web.JSON(result{Status: "committed", Quantity: entry.Quantity})
	}
}
