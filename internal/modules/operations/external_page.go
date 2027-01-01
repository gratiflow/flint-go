package operations

import (
	"cmp"
	"context"
	"encoding/base64"
	"fmt"
	"slices"
	"strconv"
	"time"

	"go.laravel.com/crypt"

	"github.com/gratiflow/flint-go/internal/panel"
	"github.com/gratiflow/flint-go/internal/panelweb"
	"github.com/gratiflow/flint-go/resource"
)

// One global exclusive boundary: newest first, then native before external,
// then ascending source ID and descending private ID within each source.
// Only the last row actually displayed advances the cursor.
type operationPosition struct {
	Time   int64  `json:"time"`
	Source string `json:"source"`
	ID     string `json:"id"`
}

func (pos operationPosition) nativeAfter() string {
	if pos.Source == "" {
		return pos.ID
	}
	// All native nonces at this instant precede the external row.
	return fmt.Sprintf("%016x%032x", pos.Time, 0)
}

func (pos operationPosition) query(source string) ExternalQuery {
	q := ExternalQuery{Limit: operationPageSize + 1}
	if pos.ID == "" {
		return q
	}
	q.Before = time.Unix(0, pos.Time).UTC()
	switch {
	case source == pos.Source:
		q.BeforeID = pos.ID
	case source > pos.Source:
		// This source has yet to emit any rows at the boundary instant.
		q.Before = q.Before.Add(time.Nanosecond)
	}
	return q
}

type externalToken struct {
	Binding  string            `json:"binding"`
	Action   string            `json:"action"`
	Position operationPosition `json:"position"`
	Status   string            `json:"status"`
}

const (
	externalCursor = "page"
	tokenMaxBytes  = 1536
)

func (p *Service) externalBinding(ctx context.Context, owner operationOwner) string {
	keys := make([]string, 0, 3+len(p.cfg.ExternalSources))
	keys = append(keys, "flint/operations/external/v1", owner.key, panelweb.BasePath(ctx))
	for _, source := range p.cfg.ExternalSources {
		keys = append(keys, source.ID)
	}
	return panel.OperationHash(keys...)
}

// Laravel seals both command and paging state. Re-encode its base64 envelope
// with the URL alphabet so the entire handle fits in a single path segment.
func (token externalToken) seal(ctx context.Context) (string, error) {
	sealed, err := crypt.Encrypt(ctx, token)
	if err != nil {
		return "", err
	}
	data, err := base64.StdEncoding.DecodeString(sealed)
	if err != nil {
		return "", err
	}
	if base64.RawURLEncoding.EncodedLen(len(data)) > tokenMaxBytes {
		return "", resource.ErrInvalidQuery
	}
	return base64.RawURLEncoding.EncodeToString(data), nil
}

func openExternal(ctx context.Context, value, binding, action string) (externalToken, error) {
	if value == "" || len(value) > tokenMaxBytes {
		return externalToken{}, resource.ErrInvalidQuery
	}
	data, err := base64.RawURLEncoding.Strict().DecodeString(value)
	if err != nil || base64.RawURLEncoding.EncodeToString(data) != value {
		return externalToken{}, resource.ErrInvalidQuery
	}
	token, err := crypt.Decrypt[externalToken](ctx, base64.StdEncoding.EncodeToString(data))
	if err != nil || token.Binding != binding || token.Action != action || token.Position.ID == "" {
		return externalToken{}, resource.ErrInvalidQuery
	}
	return token, nil
}

type centerRow struct {
	position operationPosition
	native   *Operation
	source   *ExternalSource
	item     *ExternalOperation
}

func compareRows(a, b centerRow) int {
	return cmp.Or(
		cmp.Compare(b.position.Time, a.position.Time),
		cmp.Compare(a.position.Source, b.position.Source),
		cmp.Compare(b.position.ID, a.position.ID),
	)
}

func (p *Service) mergeOperations(
	ctx context.Context, owner operationOwner, after operationPosition, native OperationPage,
) ([]centerRow, centerCounts, bool, error) {
	rows := make([]centerRow, 0, len(native.Items))
	counts := centerCounts{active: native.Active, unread: native.Unread}
	for i := range native.Items {
		op := &native.Items[i]
		// The displayed creation time is rounded to milliseconds. The ID
		// stores the original nanoseconds followed by the random nonce.
		if !validOperationID(op.ID) {
			return nil, counts, false, resource.ErrInvalidQuery
		}
		ns, err := strconv.ParseInt(op.ID[:16], 16, 64)
		if err != nil {
			return nil, counts, false, err
		}
		rows = append(rows, centerRow{native: op, position: operationPosition{Time: ns, ID: op.ID}})
	}
	for i := range p.cfg.ExternalSources {
		source := &p.cfg.ExternalSources[i]
		items := counts.read(ctx, *source, owner.externalActor(), after.query(source.ID))
		for j := range items {
			item := &items[j]
			rows = append(rows, centerRow{
				source: source, item: item,
				position: operationPosition{Time: item.CreatedAt.UnixNano(), Source: source.ID, ID: item.ID},
			})
		}
	}
	slices.SortFunc(rows, compareRows)
	more := len(rows) > operationPageSize || native.Next != ""
	return rows[:min(operationPageSize, len(rows))], counts, more && !counts.partial, nil
}
