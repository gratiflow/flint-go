# Мониторинг, журнал аудита, SQL Inspector и метрики

Flint предоставляет набор встроенных read-only модулей для эксплуатации и
отладки: мониторинг очередей, журнал Laravel Workflows, аудит событий, SQL
`Inspector` и экспорт метрик Prometheus (`telemetry`). Каждый модуль защищён
отдельным разрешением и не открывает данные обычным пользователям CRUD.

## Мониторинг очередей (`monitor.Queues`)

Когда в таблице заданий доступно меньше 640 CSS-пикселей, React и Vue
показывают значения рядом с подписями. В режиме **Адаптивно** действия
идут после данных задания. Для сравнения столбцов выберите **Таблица**.
Браузер запоминает выбор для панели и рабочего пространства, если доступно
локальное хранилище. Таблицы с историей попыток или несколькими ссылками
сохраняют горизонтальную прокрутку. На узком экране действия прокручиваются
вместе с остальными столбцами.

Отображает глубину и состояние явно перечисленных очередей Laravel Go (а также
опциональных кастомных источников `monitor.QueueSnapshotSource`), не регистрируя
собственных воркеров и не изменяя задания:

```go
queues := monitor.Queues(monitor.QueueOptions{
    Targets: []monitor.QueueTarget{
        {Connection: "database", Queue: "default", Title: "Основная очередь"},
        {Connection: "database", Queue: "flint-operations", Title: "Операции панели"},
    },
})
```

Доступ к странице регулируется глобальным правом `queues:view`.
По умолчанию оно открывает все перечисленные очереди Laravel. Чтобы ограничить
доступ к одной из них, задайте поле `Policy` у соответствующего `QueueTarget`.

```go
target.Policy = &monitor.QueuePolicy{
    Authorize: func(ctx context.Context, action monitor.QueueAction) error {
        return emailQueuePolicy.Check(ctx, action)
    },
}
```

Верните `nil` для разрешения операции или `resource.ErrForbidden` для отказа.
Flint проверяет `monitor.QueueViewSummary` до чтения счётчиков и показа
очереди на страницах очередей и состояния служб, а также в виджете.
Для ссылки на задания, перехода по прямому адресу и удаления задачи
пробуждения завершённого сценария дополнительно нужен `monitor.QueueInspectJobs`.
Ограничение действует и для владельца. Проверки владельца и доступа к
сценарию сохраняются. Передавайте один и тот же `QueueTarget` в
`monitor.Queues` и `monitor.QueueHealthSource`. При `Policy: nil` действуют
глобальные права. Пустая политика `&monitor.QueuePolicy{}` скрывает очередь.

Для внешнего источника можно задать `QueueSnapshotSource.Authorize` типа
`func(context.Context) error`.
Верните `nil`, чтобы разрешить чтение. При любой ошибке Flint пропустит
источник и не вызовет `Read`. Если передать тот же источник в
`monitor.QueueHealthSource`, ограничение сохранится на странице состояния
служб и в виджете.

`monitor.Queues` также работает **без** очередей Laravel (`len(Targets) == 0`),
если передать `Snapshots` или `Adapters` (`monitor.ExternalQueueAdapter`) —
например, для PostgreSQL Outbox. Адаптер поддерживает сводку, безопасный список
заданий (статус, попытки, санитизированный `LastError` без сырого payload,
раскрываемую историю попыток `History`) и идемпотентный `Retry` под отдельным
правом `monitor.QueuesRetry` (`queues:retry`) с записью в `Config.Journal`.
Идемпотентность повторного запуска задачи обеспечивает сам адаптер; ошибки
пользовательского callback `Audit` логируются предупреждением и фиксируются
в журнале.

Чтобы ограничить доступ к конкретному адаптеру, задайте
`ExternalQueueAdapter.Authorize`. В обработчике можно получить пользователя
через `flint.PrincipalFrom(ctx)`. Для разрешения операции верните `nil`,
для отказа — `resource.ErrForbidden`. Проверка не должна менять данные.

```go
adapter.Authorize = func(ctx context.Context, action monitor.QueueAction) error {
    return outboxPolicy.Check(ctx, action)
}
```

| Операция | Что запрещает отказ |
| --- | --- |
| `monitor.QueueViewSummary` | Чтение счётчиков, показ источника, просмотр и повтор заданий |
| `monitor.QueueInspectJobs` | Показ ссылки на задания, их чтение и повтор |
| `monitor.QueueRetryJob` | Показ кнопки повтора и повторный запуск |

Flint заново проверяет права при прямом запросе. Для повтора нужны все три
разрешения адаптера и глобальное право `queues:retry`. В режиме предпросмотра
роли повтор недоступен. Если `Authorize` не задан, действуют прежние глобальные
права. Адаптер сам проверяет, можно ли повторить конкретное задание.

## Мониторинг состояния служб (`monitor.Health`)

Модуль `monitor.Health(monitor.HealthConfig{Sources: ...})` добавляет страницу
`/health` (`Flint/Monitor/Health`) и опциональный виджет на дашборде под правом
`monitor.HealthView` (`health:view`) без сторонних зависимостей в корневом
`go.mod`. Подключайте проверки PostgreSQL, Redis, heartbeat воркеров,
планировщика и внешних интеграций через `monitor.HealthSource`, а контроль
задержки и простоя воркеров очередей — через готовый
`monitor.QueueHealthSource(monitor.QueueHealthConfig{...})` (отслеживает
возраст старейшей ожидающей задачи относительно `WarnLag` / `FailLag`).

Поле `HealthSource.Authorize` типа `func(context.Context) error` позволяет
ограничить целую группу проверок. При ошибке Flint скроет её до вызова
`Read`. Внутри доступной группы действуют ограничения отдельных источников.
Счётчики, время ожидания и штатные ошибки на странице и в виджете отображаются
на языке пользователя. Шаблоны `{pending} pending, {active} active` и
`Oldest job waiting {age}` можно переопределить через `LocaleOptions.Messages`
или Laravel lang. Текст `HealthCheckResult.Summary` от приложения Flint
показывает без изменений.

## Мониторинг воркфлоу (`monitor.Workflows`)

Показывает сводки выполнений из нативного журнала Laravel Workflows с
ограниченными агрегатами (никогда не загружает полезную нагрузку запусков для
подсчётов):

```go
wf := monitor.Workflows(monitor.WorkflowConfig{
    Scenarios: map[string]monitor.WorkflowScenario{
        monitor.AdminInvitationWorkflowName: monitor.AdminInvitationScenario(),
    },
    DefaultJournalSummary: true,
})
```

Права доступа разделены на просмотр запусков (`workflows:view`) и просмотр
безопасных кодов ошибок (`workflows:errors:view`).

## Журнал аудита (`history.AuditModule` и `history.AuditFrom`)

Подключите `history.AuditModule()` (или `history.AuditFrom(...)` для переключения
между журналом приложения и отдельными бизнес-БД), чтобы дать сотрудникам с
правом `audit.view` фильтрацию заголовков событий по ресурсу, записи,
каналу и датам UTC. Журнал скрывает недоступные субъекты, не выводит сырые
метаданные и работает через те же политики в Go (`panel.History().AuditEvents`).

## SQL Inspector (`github.com/gratiflow/flint-go/inspector`)

Для типового подключения с RBAC достаточно добавить `flint.WithSQLInspector(...)`
в `BaseModules`/`FullModules` или `flint.SQLInspectorModule(...)`: регистрируются
права `flint.InspectorView` (`flint.inspector.view`) и `flint.InspectorDebug`
(`flint.inspector.debug`), а `QueryListener` привязывается через `panel.Run` или
`panel.InstallOptions(&options)`.

Пакет `inspector` добавляет диагностическую панель запросов, маршрутов и
таймингов для локальной разработки и контролируемой отладки:

- Режимы работы: `inspector.Off`, `inspector.Basic`, `inspector.Detailed`,
  `inspector.Debug`.
- Встроенная привязка к текущей странице (flash-данные не утекают между
  разными вкладками) и строгий допуск через `inspector.Access`.

## Метрики Prometheus (`github.com/gratiflow/flint-go/telemetry`)

Подключите `telemetry.New(telemetry.Config{Mode: telemetry.Basic})` (или
`telemetry.Extended`), чтобы собирать тайминги HTTP-запросов, попытки заданий
очереди (`flint_queue_attempts_*` строго из событий `queue.JobProcessed`),
раздельные служебные события рантайма и восстановления
(`flint_runtime_events_*` по `kind` и `outcome`), попадания в кэш и статистику
импорта. Отдавайте метрики на защищённом внутреннем маршруте хоста через
`telemetry.WritePrometheus(w, monitor, false)` (третий аргумент указывает,
экспортируются ли метрики воркера очередей).

Дополнительные детали — в [Queue monitor (EN)](../monitoring-and-observability.md),
[Workflow monitor (EN)](../monitoring-and-observability.md),
[Observability (EN)](../monitoring-and-observability.md) и [History and audit log (EN)](../actions-and-data.md).
