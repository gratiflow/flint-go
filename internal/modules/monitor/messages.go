package monitor

import (
	"context"
	"strconv"
	"strings"
	"time"

	"github.com/gratiflow/flint-go/internal/locale"
	"github.com/gratiflow/flint-go/internal/panelweb"
)

var monitorRussian = map[string]string{
	"Check failed":                       "Проверка завершилась ошибкой",
	"Check timed out":                    "Время проверки истекло",
	"Healthy":                            "В норме",
	"Warning":                            "Внимание",
	"Failed":                             "Ошибка",
	"Skipped":                            "Пропущено",
	unknownStatus:                        "Неизвестный статус",
	"External":                           "Внешняя очередь",
	"Laravel Queue":                      "Очередь Laravel",
	"In less than a minute":              "Меньше чем через минуту",
	delayMinutes:                         "Через {minutes} мин",
	delayHours:                           "Через {hours} ч {minutes} мин",
	"Queue manager unavailable":          "Сервис очередей недоступен",
	"Queue connection unavailable":       "Подключение к очереди недоступно",
	"Queue status unavailable":           "Состояние очереди недоступно",
	"Driver does not report queue sizes": "Драйвер не сообщает размер очереди",
	"Queue snapshot reader is not configured":     "Чтение метрик очереди не настроено",
	"Queue snapshot unavailable":                  "Метрики очереди недоступны",
	"Queue snapshot reported no metrics":          "Источник не вернул метрики очереди",
	"Queue lag within threshold; counts unknown":  "Задержка в норме, количество задач неизвестно",
	"{pending} pending, {active} active":          "В очереди — {pending}, в работе — {active}",
	"{pending} pending, active unknown":           "В очереди — {pending}, число задач в работе неизвестно",
	"pending unknown, {active} active":            "Размер очереди неизвестен, в работе — {active}",
	"{pending} pending; oldest job waiting {age}": "В очереди — {pending}, самая старая задача ждёт {age}",
	"Oldest job waiting {age}":                    "Самая старая задача ждёт {age}",
	"{count} h":                                   "{count} ч",
	"{count} min":                                 "{count} мин",
	"{count} s":                                   "{count} с",
	"{count} recorded attempts":                   "Записано попыток — {count}",
}

// Only built-in messages go through this path. A host's summary is already
// display text, even when it happens to match a catalog key.
func monitorText(ctx context.Context, key string, params ...string) string {
	language := panelweb.ContextLocale(ctx)
	text, ok := panelweb.TranslateMessage(ctx, language, key)
	if !ok {
		switch key {
		case delayMinutes:
			text, ok = legacyDelayTemplate(ctx, language, "In %d min", "{minutes}")
		case delayHours:
			text, ok = legacyDelayTemplate(ctx, language, "In %d h %02d min", "{hours}", "{minutes}")
		}
	}
	if !ok {
		text = key
		if locale.Base(language) == "ru" && monitorRussian[key] != "" {
			text = monitorRussian[key]
		}
	}
	if len(params) == 0 {
		return text
	}
	return strings.NewReplacer(params...).Replace(text)
}

// Legacy integer verbs identify fields by position. EligibilityDelay already
// formats each value, so only translate %d, %02d and literal %%.
func legacyDelayTemplate(ctx context.Context, language, key string, fields ...string) (string, bool) {
	text, ok := panelweb.TranslateMessage(ctx, language, key)
	if !ok {
		return "", false
	}
	var template strings.Builder
	for {
		literal, rest, found := strings.Cut(text, "%")
		_, _ = template.WriteString(literal)
		if !found {
			return template.String(), len(fields) == 0
		}
		if text, ok = strings.CutPrefix(rest, "%"); ok {
			_ = template.WriteByte('%')
			continue
		}
		text, ok = strings.CutPrefix(rest, "d")
		if !ok {
			text, ok = strings.CutPrefix(rest, "02d")
		}
		if !ok || len(fields) == 0 {
			return "", false
		}
		_, _ = template.WriteString(fields[0])
		fields = fields[1:]
	}
}

func waitAge(ctx context.Context, age time.Duration) string {
	age = age.Round(time.Second)
	var parts []string
	for _, unit := range []struct {
		size time.Duration
		key  string
	}{{time.Hour, "{count} h"}, {time.Minute, "{count} min"}, {time.Second, "{count} s"}} {
		count := age / unit.size
		if count > 0 || (unit.size == time.Second && len(parts) == 0) {
			parts = append(parts, monitorText(ctx, unit.key, "{count}", strconv.FormatInt(int64(count), 10)))
		}
		age %= unit.size
	}
	return strings.Join(parts, " ")
}
