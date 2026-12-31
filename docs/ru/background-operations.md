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
- Кастомные подключения и очереди для приглашений и отложенных уведомлений
  задаются через `InvitationConnection` / `InvitationQueue` в `adminauth.Config`
  и `Connection` / `Queue` в `inbox.Options`.
- Воркер не наследует HTTP-сессию браузера: перед выполнением он
  восстанавливает владельца операции, повторно проверяет актуальные права в
  основной БД и при отзыве доступа завершает задачу со статусом
  `operations.Failed` (`code = "forbidden"`).
- Поставить экспорт в очередь программно можно через
  `panel.Operations().QueueExport(ctx, "orders", operations.QueueExportRequest{...})`.

При обновлении списка операций и переходе по его страницам SDK передаёт
непрозрачную метку `scope` в заголовке `X-Flint-Operation-Scope`. Если
владелец или раздел данных сменился, следующий запрос получит HTTP 403
с кодом `operation_scope_changed`. Клиент очистит список и счётчики
и предложит перезагрузить страницу. Для этой проверки обновите сервер
и пересоберите клиент. Старые клиенты могут не передавать заголовок.
Сервер по-прежнему проверяет права при каждом запросе.

## Встроенные воркеры в процессе HTTP-сервера

Чтобы запускать воркеры в одном процессе с панелью, передайте модуль `bg`
в `flint.Shell(ops, inbox.Module(), bg)` в примере выше. Воркеры запускаются
только при старте HTTP-сервера через `panel.Run` или
[`panel.RunServerRuntime`](modules-and-slots.md#жизненный-цикл-и-panelrun).
Команды `migrate` и `flint:doctor` их не запускают.

```go
bg := flint.WithEmbeddedBackground(flint.EmbeddedBackgroundConfig{
    Queues: []flint.EmbeddedQueueWorker{
        {Queues: []string{"default", "flint-operations"}, Concurrency: 2},
    },
    OperationsMaintenance: true,
    RecoveryInterval:      time.Minute,
    DrainTimeout:          15 * time.Second,
})
```

При запуске одна фоновая горутина сразу выполняет первый проход. HTTP-сервер
и воркеры могут обрабатывать запросы и задания, пока идёт восстановление.
В каждом проходе Flint выполняет включённые этапы по порядку.

1. Восстанавливает приглашения администраторов. По умолчанию `InviteRecovery`
   включён, если панель поддерживает приглашения.
2. Восстанавливает сценарии Laravel. По умолчанию `WorkflowRecovery` включён,
   если Laravel хранит состояние сценариев в базе данных.
3. Один раз обслуживает операции, если задано `OperationsMaintenance: true`.
   Flint восстанавливает зависшие операции, помечает устаревшие результаты,
   очищает файлы и квитанции, повторяет подтверждения и отправляет уведомления.
   При запуске и в `flint:doctor` Flint проверяет, что воркер из `Queues`
   слушает нужную очередь на том же подключении, что и `operations.Module`.
   Если флаг выключен, оставьте для этой очереди внешний `queue:work`.

После первого прохода Flint запускает таймер с интервалом `RecoveryInterval`
(по умолчанию одна минута). Та же горутина повторяет этапы последовательно,
поэтому проходы в ней не пересекаются. При ошибке этапа Flint записывает
предупреждение, отправляет событие телеметрии `embedded_recovery` с результатом
`error` и продолжает проход.

На подключениях с поддержкой отложенных заданий Laravel пропускает сценарии
в состояниях `pending` и `waiting`, если с назначенного времени `WakeAt`
прошло меньше 15 минут. Исходное задание ещё может находиться в очереди.
Возможны повторные запуски, поэтому обработчики должны быть идемпотентными.

При остановке Flint прекращает брать новые задания и пропускает оставшиеся
этапы восстановления. Уже начатым задачам он даёт `DrainTimeout` (по умолчанию
15 секунд), затем отменяет их контекст и ждёт завершения до `app.Close()`.

### Блокировка базы данных перед запуском

Если до запуска воркеров и восстановления нужно получить блокировку БД,
укажите модуль готовности как зависимость `bg` через `Module.Requires`.
Flint запускает зависимости первыми. Функцию `acquireDatabaseLock` с сигнатурой
`func(context.Context) (func(), error)` реализует приложение. Блокировка должна
действовать до вызова возвращённой функции `release`.

```go
ready := flint.Module{
    ID: "app.database-ready",
    ServerRuntime: func(ctx context.Context, next func(context.Context) error) error {
        release, err := acquireDatabaseLock(ctx)
        if err != nil {
            return err
        }
        defer release()
        return next(ctx)
    },
}
bg.Requires = append(bg.Requires, ready.ID)
modules := flint.Shell(ops, inbox.Module(), ready, bg)
```

Передайте `modules...` в `flint.New`. Если получить блокировку не удалось,
`ServerRuntime` вернёт ошибку до запуска воркеров, восстановления и HTTP-сервера.
При остановке `next(ctx)` вернёт управление после завершения воркеров и
восстановления. Если снять блокировку сразу при отмене контекста, активные
задания могут остаться без защиты.

Если включены Access и обработчик почты для входа в панель, они запускаются
до вызова `ServerRuntime` модулей. Если этим службам тоже нужна блокировка,
получите её в приложении перед вызовом `panel.RunServerRuntime` и удерживайте
до его завершения.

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

### Текст на языке получателя

Обычный `inbox.Message` сохраняет готовый текст без чтения языковых настроек.
Для персональной рассылки подключите `go.laravel.com/lang` и вызовите
`WithText`. В этом примере приложение уже проверило, что все операторы могут
видеть заказ. В других случаях проверьте доступ к записи по
`flint.PrincipalFrom(to)` перед добавлением подробностей.

```go
delivery := panel.Inbox().WithText(func(to context.Context) (inbox.Text, error) {
    return inbox.Text{
        Title:   lang.Get(to, "Order shipped"),
        Message: lang.Get(to, "Order #:id is on its way.", "id", orderID),
    }, nil
})
return delivery.QueueRole(ctx, "operators", inbox.Message{
    IdempotencyKey: eventKey,
    Kind:           "orders.shipped",
})
```

`WithText` возвращает копию сервиса. В [рабочем примере](../../testdata/docs/office/notifications.go)
использован `Notify`. Так же работают `Queue`, `NotifyRole`, `NotifyAdmins` и
`QueueAdmins`. Вызов `WithText(nil)` возвращает обычную отправку. Функция
заменяет обе строки целиком. Заголовок обязателен и занимает до 255 байт
UTF-8, тело может быть пустым и занимает до 16 384 байт.

Flint проверяет доступ и раздел данных. Если настроен `Scope` и отправка идёт
вне запроса самого получателя к панели, Flint вызывает `Restore` и повторно
проверяет доступ и раздел в восстановленном контексте до подготовки текста.
Затем Flint выбирает язык получателя,
при отсутствии настройки — язык панели, при выключенном Locale — английский.
Добавьте в `lang/ru.json` перевод «Заказ отправлен» для `Order shipped` и
«Заказ № :id в пути.» для второго ключа. `lang.Get` использует каталог
Laravel. Готовое сообщение Flint сохраняет как есть.

Функция вызывается один раз для каждого допущенного получателя **до постановки
в очередь**. Воркер повторно проверяет доступ и раздел данных. Повтор задания
сохраняет текст. Повторный вызов из приложения снова запускает функцию,
поэтому избегайте побочных эффектов. При частичном успехе рассылка возвращает
объединённую ошибку, а успешные доставки сохраняются. Повторяйте ключ события
только с тем же содержимым. Изменённый текст с прежним ключом сохранённой записи
приведёт к `inbox.ErrConflict` при записи, в том числе в воркере.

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
