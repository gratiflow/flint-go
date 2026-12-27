# Фоновые операции и центр уведомлений

Тяжёлые выгрузки CSV/XLSX и массовый импорт в Flint выполняются через штатные
очереди Laravel Go (`go.laravel.com/queue`), а результаты и системные события
доставляются сотруднику через личный центр уведомлений (`NotificationCenter`)
и персональные настройки каналов (`NotificationPreferences`).

## Подключение фоновых операций (`BackgroundOperations`)

Модуль `operations.Module(...)` добавляет экран **Мои операции**,
хранит историю задач, файлы выгрузок на приватном диске и повторно проверяет
права сотрудника перед запуском воркера и перед каждым скачиванием файла:

```go
ops := operations.Module(operations.Config{
    Disk:  "private",
    Queue: "flint-operations",
})

panel := flint.New(flint.Config{
    ClientFS:  flintreact.FS(),
    LoginURL:  "/staff/sign-in",
    Authorize: authorizeStaff,
}, flint.Shell(ops, inbox.Module())...)
```

- Запускайте воркер очередью Laravel Go из того же бинарника:
  `go run . queue:work --queue=flint-operations`.
- Для небольших single-binary установок доступен опциональный модуль
  `flint.WithEmbeddedBackground(flint.EmbeddedBackgroundConfig{...})`: он
  запускает воркер выбранных очередей и периодические тики восстановления
  приглашений/сценариев только внутри HTTP-сервера (`panel.Run` или
  `panel.RunServerRuntime`, никогда в `migrate` или `flint:doctor`) и ждёт
  завершения активных задач в пределах `DrainTimeout` до `app.Close()`.
  Чтобы полностью заменить внешний `queue:work` для `operations.Module`
  (восстановление зависших операций, очистка файлов и receipts, повтор
  подтверждений и уведомлений), явно задайте `OperationsMaintenance: true` и
  укажите очередь `operations` в `Queues` (проверяется при старте и в
  `flint:doctor`). Без этого флага обслуживание `operations` выполняет
  внешний `queue:work`.
- Кастомные подключения и очереди для приглашений и отложенных уведомлений
  задаются через `InvitationConnection` / `InvitationQueue` в `adminauth.Config`
  и `Connection` / `Queue` в `inbox.Options`.
- Воркер не наследует HTTP-сессию браузера: перед выполнением он
  восстанавливает владельца операции, повторно проверяет актуальные права в
  основной БД и при отзыве доступа завершает задачу со статусом
  `operations.Failed` (`code = "forbidden"`).
- Поставить экспорт в очередь программно можно через
  `panel.Operations().QueueExport(ctx, "orders", operations.QueueExportRequest{...})`.

## Центр уведомлений (`inbox.Module`)

`NotificationCenter` добавляет колокольчик в шапке панели с личным списком
событий, отметками о прочтении и безопасными переходами по ссылкам.
Отправлять уведомления из бизнес-логики хоста удобно через `panel.Inbox().Notify`
(внутри текущей транзакции БД) или `panel.Inbox().Queue` (через очередь).

Компилируемый пример из `testdata/docs/office/notifications.go`:

<!-- source: testdata/docs/office/notifications.go | func ExportReady -->
```go
func ExportReady(ctx context.Context, panel *flint.Panel, recipient flint.Principal, exportID string) error {
    return panel.Inbox().Notify(flint.WithPrincipal(ctx, recipient), inbox.Message{
        IdempotencyKey: "posts.export." + exportID,
        Kind:           "posts.export.ready",
        Title:          "Post export ready",
        Message:        "Open your exports to download the file.",
    })
}
```

- `IdempotencyKey` защищает от дубликатов при повторной доставке задачи из очереди.
- Для массовой рассылки событий по роли Access (с опциональными `access.ScopeRef`)
  или всем активным администраторам используйте `panel.Inbox().NotifyRole`,
  `QueueRole`, `NotifyAdmins` и `QueueAdmins`: получатели автоматически
  дедуплицируются, а ключи идемпотентности выводятся индивидуально на каждого
  адресата.
- На клиенте вызовите `refreshNotificationCenter()` после завершения собственной
  операции, чтобы сразу обновить счётчик непрочитанных без перезагрузки страницы.

## Персональные каналы (`inbox.Preferences`)

Чтобы сотрудник сам выбирал канал доставки для каждого типа событий
(например, `inbox.Inbox`, `inbox.Mail`,
`inbox.Telegram` или отключение через `inbox.Off` для
необязательных событий), подключите `inbox.Preferences(...)`.
Проверенные контакты передаются сервером через функцию `VerifiedContacts` и
никогда не вводятся напрямую через форму настроек.

Подробные сценарии перезапуска воркера и отзыва прав — в
[Background operations (EN)](../background-operations.md) и
[Notification center (EN)](../background-operations.md).
