package monitor

import (
	"testing"
	"time"

	"github.com/gratiflow/flint-go/internal/locale"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

func TestEligibilityDelay(t *testing.T) {
	t.Parallel()
	ru := panelweb.WithNoticeLocaleContext(t.Context(), "ru-RU")
	for _, tc := range []struct {
		delay  time.Duration
		en, ru string
	}{
		{time.Minute - 1, "In less than a minute", "Меньше чем через минуту"},
		{time.Minute, "In 1 min", "Через 1 мин"},
		{time.Hour - 1, "In 59 min", "Через 59 мин"},
		{time.Hour, "In 1 h 00 min", "Через 1 ч 00 мин"},
		{123 * time.Minute, "In 2 h 03 min", "Через 2 ч 03 мин"},
	} {
		if got := EligibilityDelay(t.Context(), tc.delay); got != tc.en {
			t.Errorf("English %v: got %q, want %q", tc.delay, got, tc.en)
		}
		if got := EligibilityDelay(ru, tc.delay); got != tc.ru {
			t.Errorf("Russian %v: got %q, want %q", tc.delay, got, tc.ru)
		}
	}
	overrides := panelweb.WithLocaleOptions(ru, locale.Options{Messages: map[string]map[string]string{
		"ru": {
			"In %d min":                  "Осталось %d мин",
			"In %d h %02d min":           "Старый шаблон %d:%02d",
			"In {hours} h {minutes} min": "Минуты {minutes}, часы {hours} · 100%",
		},
	}})
	if got := EligibilityDelay(overrides, 7*time.Minute); got != "Осталось 7 мин" {
		t.Errorf("legacy delay template: %q", got)
	}
	if got := EligibilityDelay(overrides, 64*time.Minute); got != "Минуты 04, часы 1 · 100%" {
		t.Errorf("named delay template: %q", got)
	}
}

func TestSnapshotBackendLabelOnlyTranslatesNativeQueues(t *testing.T) {
	t.Parallel()
	ctx := panelweb.WithNoticeLocaleContext(t.Context(), "ru")
	table := snapshotTable(ctx, []Queue{{Title: "Laravel Queue"}}, []Snapshot{{Backend: "Laravel Queue"}})
	if table.Rows[0][0].Text != "Очередь Laravel" || table.Rows[0][1].Text != "Laravel Queue" ||
		table.Rows[1][0].Text != "Laravel Queue" {
		t.Fatalf("native and host labels: %+v", table.Rows)
	}
}
