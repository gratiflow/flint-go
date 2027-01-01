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
			"In {minutes} min":           "Минуты {minutes}",
			"In {hours} h {minutes} min": "Минуты {minutes}, часы {hours} · 100%",
		},
	}})
	if got := EligibilityDelay(overrides, 7*time.Minute); got != "Минуты 7" {
		t.Errorf("named minutes template: %q", got)
	}
	if got := EligibilityDelay(overrides, 64*time.Minute); got != "Минуты 04, часы 1 · 100%" {
		t.Errorf("named delay template: %q", got)
	}
}

func TestEligibilityDelayLegacyTemplates(t *testing.T) {
	t.Parallel()
	ru := panelweb.WithNoticeLocaleContext(t.Context(), "ru-RU")
	const (
		minutesKey = "In %d min"
		hoursKey   = "In %d h %02d min"
	)
	for _, tc := range []struct {
		key, template string
		delay         time.Duration
		want          string
	}{
		{hoursKey, "Через %d ч %d мин", 123 * time.Minute, "Через 2 ч 03 мин"},
		{hoursKey, "Осталось %d:%d", 123 * time.Minute, "Осталось 2:03"},
		{hoursKey, "Старый шаблон %d:%02d", 64 * time.Minute, "Старый шаблон 1:04"},
		{hoursKey, "%%d · %02d:%d · 100%%", 64 * time.Minute, "%d · 1:04 · 100%"},
		{minutesKey, "Осталось %d мин", 7 * time.Minute, "Осталось 7 мин"},
		{minutesKey, "Осталось %02d мин", 7 * time.Minute, "Осталось 7 мин"},

		// Incompatible overrides must fall back to the localized built-in message.
		{hoursKey, "Скоро", 64 * time.Minute, "Через 1 ч 04 мин"},
		{hoursKey, "Осталось %d", 64 * time.Minute, "Через 1 ч 04 мин"},
		{hoursKey, "%d:%02d:%d", 64 * time.Minute, "Через 1 ч 04 мин"},
		{hoursKey, "%s %d:%02d", 64 * time.Minute, "Через 1 ч 04 мин"},
		{hoursKey, "%d:%d · 100%", 64 * time.Minute, "Через 1 ч 04 мин"},
		{minutesKey, "%%d", 7 * time.Minute, "Через 7 мин"},
		{minutesKey, "%d и %d", 7 * time.Minute, "Через 7 мин"},
		{minutesKey, "%d %v", 7 * time.Minute, "Через 7 мин"},
	} {
		ctx := panelweb.WithLocaleOptions(ru, locale.Options{Messages: map[string]map[string]string{
			"ru": {tc.key: tc.template},
		}})
		if got := EligibilityDelay(ctx, tc.delay); got != tc.want {
			t.Errorf("legacy %q = %q for %v: got %q, want %q", tc.key, tc.template, tc.delay, got, tc.want)
		}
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
