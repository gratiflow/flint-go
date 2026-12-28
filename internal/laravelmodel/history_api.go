package laravelmodel

import (
	"errors"
	"fmt"
	"slices"
)

// ValidateHistoryFields checks the static ceiling for a history publication.
// HistoryAccess still narrows it for the current caller and record.
func ValidateHistoryFields(source Compiled, fields []string, restore bool) error {
	model, ok := source.(interface{ historyConfig() *historyConfig })
	if !ok {
		return errors.New("history requires an auditable resource")
	}
	cfg := model.historyConfig()
	if cfg == nil || cfg.view == nil {
		return errors.New("history requires AuthorizeView")
	}
	allowed := cfg.fields
	if restore {
		// Binding checks the revision, policies, masks and writer eligibility.
		allowed = cfg.restorable
	}
	for _, key := range fields {
		if !slices.Contains(allowed, key) || slices.Contains(cfg.mask, key) {
			return fmt.Errorf("unavailable history field %q", key)
		}
	}
	return nil
}
