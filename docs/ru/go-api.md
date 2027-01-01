# Программный Go API панели

Для HTTP API с собственной авторизацией см. [REST API ресурсов](resource-api.md).

Все операции панели доступны не только через браузер, но и напрямую из кода
приложения Laravel Go — в фоновых воркерах, консольных командах Artisan,
собственных HTTP-обработчиках и тестах. Каждая операция выполняется через
типизированные под-фасады на `*flint.Panel` с проверкой тех же политик и
ограничений выборки, что действуют в веб-интерфейсе.

## Как выбрать точку расширения

Сначала найдите сервис Laravel Go и политику, по которой приложение уже
обрабатывает запрос. В таблице собраны исполняемые примеры из репозитория
Flint с публичными путями импорта. Сигнатуры есть в
[справочнике Go](../../reference/packages.md) и [руководстве по SDK](sdk.md).

| Задача | Публичный API и пример | Что проверить |
| --- | --- | --- |
| Подключить панель или выбрать готовый состав модулей | [`github.com/gratiflow/flint-go` в минимальном приложении](https://github.com/gratiflow/flint-go/blob/main/examples/minimal/main.go) и [`Shell`, `BaseModules`, `FullModules`](https://github.com/gratiflow/flint-go/blob/main/presets_test.go) | Сравните маршруты с явной регистрацией. Отдельно подключите почту и приглашения. |
| Сохранить обработчик, политику и валидацию приложения | [`go.laravel.com/web`, `go.laravel.com/validation`, `panel.FetchRoutes` и `flint.FetchTo`](https://github.com/gratiflow/flint-go/blob/main/panel_fetch_test.go) | Отправьте форму с правильными и ошибочными данными. Проверьте разрешённый и запрещённый запросы под одним префиксом. |
| Сохранить запись и обновить экран | [`go.laravel.com/db` в `categoryAudit`](https://github.com/gratiflow/flint-go/blob/main/examples/starter/bootstrap/app.go) и [уведомление об изменении](https://github.com/gratiflow/flint-go/blob/main/examples/starter/bootstrap/realtime_gateway.go) | Запишите событие аудита в транзакции. Через `db.AfterCommit` сообщите об изменении и перечитайте данные с проверкой прав. При откате уведомления быть не должно. |
| Восстановить результат команды при потере ответа | [Примеры команд `flint`](https://github.com/gratiflow/flint-go/blob/main/command_reconciliation_test.go) и [действия](actions-and-data.md) | Прежде чем предлагать повторную запись, запросите у приложения результат по исходному идентификатору. |
| Собрать повторно используемый модуль | [`github.com/gratiflow/flint-go/crud` и `resource/fields`](https://github.com/gratiflow/flint-go/blob/main/examples/starter/web/testdata/catalog/module.go) | Проверьте ссылку на настройки, диагностику схемы и видимость записей после отключения и возврата модуля. |
| Зарегистрировать страницы и поля | [Реестр React](https://github.com/gratiflow/flint-go/blob/main/examples/starter/web/testdata/catalog/ui/react/index.mjs) и [реестр Vue](https://github.com/gratiflow/flint-go/blob/main/examples/starter/web/testdata/catalog/ui/vue/index.mjs) | Сверьте ключи страниц и компонентов с манифестом сборки. |
| Собрать свой экран списка | [`@gratiflow/flint-react`](https://github.com/gratiflow/flint-go/blob/main/testdata/first-login/sdk/OrderDesk.tsx) и [`@gratiflow/flint-vue`](https://github.com/gratiflow/flint-go/blob/main/testdata/first-login/sdk/OrderDesk.vue) | Сохраните фильтры, разрешённые действия и постраничный вывод `useResourceList`. |
| Использовать форму или таблицу вне панели | [`@gratiflow/flint-react-components`](https://github.com/gratiflow/flint-go/blob/main/testdata/docs/ui/DraftList.tsx) и [`@gratiflow/flint-vue-components`](https://github.com/gratiflow/flint-go/blob/main/testdata/docs/ui/DraftList.vue) | Импортируйте `/form` и `/datagrid` напрямую. Приложение управляет данными и доступом. |
| Проверить установку | [`flint:doctor`](cli.md#проверка-обновления) и [тесты запросов](https://github.com/gratiflow/flint-go/blob/main/panel_fetch_test.go) | Сверьте клиент с отчётом сборки и проверьте обе роли. |

В корне репозитория выполните `go test . -run 'Test(Preset|DoctorRoute|PanelFetch|CommandReconciliation)'`.
Команда `make test-api-consumers` проверяет упакованные клиенты,
а `make test-generated-components` — сгенерированные страницы и виджеты.

## Стартовый набор на каждый день

Для повседневной разработки панели достаточно базовых точек входа и работы с ресурсами через `panel.Records()`:

| Задача | API | Назначение |
| --- | --- | --- |
| Собрать панель и оболочку | `flint.New`, `flint.Config`, `flint.Shell`, `flint.Module` | Подключение панели к Laravel Go, выбор клиента, URL входа и базовой политики `Authorize`. |
| Зарегистрировать модель | `flint.Model(flint.Resource[T]{...})`, `flint.CRUD` | Объявление полей, `Scope`, `Authorize`, действий и связей CRUD-ресурса. |
| Читать и обновлять записи из Go | `panel.Records()` (`List`, `Read`, `Count`, `Create`, `ReadForUpdate`, `Update`, `RunAction`) | Безопасное чтение и изменение записей из обработчиков и воркеров с учётом политик и ревизий. |
| Писать кастомные маршруты | `flint.Get`, `flint.Route`, `flint.PrincipalFrom`, `flint.Can`, `flint.PanelURL`, `flint.EditSections` | Собственные экраны, проверки разрешений и независимые секции форм внутри панели. |

## Продвинутые сервисы и интеграции

Эти модули, под-фасады и опциональные адаптеры подключаются по мере роста панели — когда нужны встроенные роли, учётные записи панели, журнал аудита, фоновые операции или распределённые блокировки:

| Задача | API | Когда использовать |
| --- | --- | --- |
| Встроенные аккаунты и RBAC | `adminauth.Module`, `access.Module`, `access.Preview` | Отдельная аутентификация сотрудников, матрица ролей и безопасный предпросмотр роли. |
| Фоновые операции и история | `panel.Operations()`, `panel.History()`, `panel.Auth()` | Постановка экспортов в очередь, чтение версий/диффов/аудита и диагностика независимой аутентификации. |
| Оформление и уведомления | `panel.Appearance()`, `panel.Inbox()` | Программная смена палитры проекта (`*appearance.ConflictError`) и доставка уведомлений в личный центр. |
| Управление ролями из Go | `panel.Access()` | Проверка разрешений и программное создание/назначение ролей RCU. |
| Опциональные интеграции | `integrations/*` (аналитика, загрузки, блокировки, MCP, OIDC) | Распределённые блокировки между репликами, resumable-загрузки, SSO и MCP-адаптеры; см. [руководство по интеграциям](integrations.md). |

## Модульная структура Go-пакетов

Корень `github.com/gratiflow/flint-go` отвечает за сборку панели (`New`, `Panel`,
`Shell`, `CRUD`, `Model`, `Resource`), маршрутизацию, автономные `Grid`/`Form`
и хелперы Eloquent CRUD (`ModelPolicy`, `AuthorizeOperations`, `ValidateForm`,
`ValidatePatchForm`, `ValidateRules`, `ValidatePatchRules`, `DeleteDenied`,
`ModeFullPage`). Доменные модули вынесены в отдельные подпакеты без циклов
импортов:

| Подпакет | Основные точки входа |
| --- | --- |
| `github.com/gratiflow/flint-go/access` | `access.Module`, `access.Config`, `access.Preview`, `access.Policies`, `access.ScopeRef` |
| `github.com/gratiflow/flint-go/adminauth` | `adminauth.Module`, `adminauth.Config`, `adminauth.SecurityConfig`, `adminauth.MFARequired` |
| `github.com/gratiflow/flint-go/profile` | `profile.Module`, `profile.StaffModule`, `profile.FieldsFromForm`, `profile.SectionFromForm` |
| `github.com/gratiflow/flint-go/operations` | `operations.Module`, `operations.Config`, `operations.Export`, `operations.Import`, `operations.ExportFile` |
| `github.com/gratiflow/flint-go/history` | `history.AuditModule`, `history.For`, `history.AuditSource` |
| `github.com/gratiflow/flint-go/inbox` | `inbox.Module`, `inbox.Preferences`, `inbox.Message`, `inbox.Kind` |
| `github.com/gratiflow/flint-go/monitor` | `monitor.Queues`, `monitor.Workflows`, `monitor.ModelFields` |
| `github.com/gratiflow/flint-go/dashboard` | `dashboard.Metric`, `dashboard.Chart`, `dashboard.CountModel`, `dashboard.SumModel`, `dashboard.AvgModel`, `dashboard.TrendCount`, `dashboard.TrendSum` |
| `github.com/gratiflow/flint-go/authmail` | `authmail.FromConfig`, `authmail.Laravel`, `authmail.NewOTP` |

## Контекст приложения и личность (`Principal`)

Внутри зарегистрированного приложения Laravel Go панель можно получить из
контекста через `flint.From(ctx)`. Для сокращения числа импортов корень `flint`
реэкспортирует основные типы ресурсов (`flint.ResourceOperation`, `flint.OpList`..`flint.OpForceDelete`,
`flint.AllRows`, `flint.ErrForbidden`, `flint.ErrNotFound`, `flint.ErrInvalidQuery`,
`resource.Presentation`, `resource.FormLayout`, `resource.Choice`, `resource.Badge`,
`resource.SummaryKind`, `resource.TrashedMode`). Перед вызовом любой операции
привяжите подтверждённую личность (`flint.Principal`) к контексту приложения с
помощью `flint.WithPrincipal`:

```go
func productDetail(
    ctx context.Context,
    app *laravel.App,
    panel *flint.Panel,
    principal flint.Principal,
    id string,
) (resource.RecordDetail, error) {
    ctx = flint.WithPrincipal(app.Context(ctx), principal)
    return panel.Records().Read(ctx, "products", id)
}
```

Передавайте `Principal` только из доверенного серверного источника (сессия,
подписанный токен, системный оператор). Конструктор `flint.Principal` сам по
себе не проверяет подлинность пользователя; при отсутствии личности методы
возвращают `flint.ErrUnauthenticated`, а при отказе политики —
`resource.ErrForbidden`.

## Карта под-фасадов `*flint.Panel`

| Под-фасад | Уровень | Основные методы | Когда использовать |
| --- | --- | --- | --- |
| `panel.Records()` | Базовый | `List`, `Read`, `Count`, `Create`, `ReadForUpdate`, `Update`, `RunAction`, `RunBulkAction`, `PreviewImport`, `ApplyImport` | Чтение, создание, обновление и импорт записей CRUD-ресурсов с соблюдением `Scope`, `Authorize`, `AuthorizeFields` и ревизий. |
| `panel.Access()` | Продвинутый | `Check`, `Evaluate`, `Read`, `Change`, `CreateRole`, `AssignRole`, `Start`, `Stop`, `WaitReady`, `Status`, `WatchChanges` | Проверка разрешений `access.Module` в обработчиках и программное управление ролями с контролем поколения RCU. |
| `panel.Auth()` | Продвинутый | `MailReady`, `ReadySSO`, `RunMail`, `RunMailCleanup`, `SSOCallbackPath`, `SessionMiddleware`, `RealtimeIdentity`, `ReadRealtimeSession` | Диагностика почтовой очереди независимой аутентификации, SSO-провайдеров и realtime-сессий. |
| `panel.Operations()` | Продвинутый | `QueueExport`, `OpenExport`, `List`, `Read`, `MarkRead`, `Dismiss` | Постановка фоновых экспортов в очередь, проверка прав при скачивании и управление списком операций сотрудника. |
| `panel.Appearance()` | Продвинутый | `Read`, `Save` | Чтение и обновление палитры/оформления проекта с оптимистичной проверкой ревизии (`*appearance.ConflictError`). |
| `panel.History()` | Продвинутый | `Read`, `Compare`, `PreviewRestore`, `Restore`, `AuditEvents` | Чтение версий записи, сравнение ревизий, предпросмотр отката и выборка журнала аудита. |
| `panel.Inbox()` | Продвинутый | `Notify`, `Queue`, `Contact`, `ResolvePreference`, `SetPreference` | Доставка личных уведомлений в центр уведомлений (внутри текущей транзакции БД или через очередь Laravel). |

## Чтение и обновление настроек оформления

Под-фасад `panel.Appearance()` использует тот же compare-and-swap сценарий,
что и экран настроек в браузере:

```go
func changePalette(
    ctx context.Context,
    app *laravel.App,
    panel *flint.Panel,
    principal flint.Principal,
    palette string,
) (appearance.Outcome, error) {
    ctx = flint.WithPrincipal(app.Context(ctx), principal)
    project, err := panel.Appearance().Read(ctx)
    if err != nil {
        return appearance.Outcome{}, err
    }
    project.Palette = palette
    return panel.Appearance().Save(ctx, project)
}
```

Если другой администратор успел сохранить настройки раньше, `Save` вернёт
ошибку `*appearance.ConflictError` с актуальным состоянием в `Current`.

## Доставка уведомлений в личный центр (`Inbox`)

Если подключён модуль `inbox.Module(...)`, привяжите к контексту
**получателя** и вызовите `panel.Inbox().Notify` (синхронно, участвует в
текущей транзакции БД) или `panel.Inbox().Queue` (через очередь Laravel):

```go
func notifyRecipient(ctx context.Context, panel *flint.Panel, recipient flint.Principal) error {
    ctx = flint.WithPrincipal(ctx, recipient)
    return panel.Inbox().Notify(ctx, inbox.Message{
        IdempotencyKey: "export-monthly-orders-2026-12",
        Kind:           "export.ready",
        Title:          "Отчёт готов",
        Message:        "Экспорт заказов за месяц завершён.",
    })
}
```

## Использование в собственных маршрутах

Внутри HTTP-обработчиков панели доступны компактные хелперы для текущего
запроса:

- `flint.PrincipalFrom(ctx)` — извлекает текущего подтверждённого `Principal`.
- `flint.Can(r.Context(), "orders.export")` и `flint.CheckPermission(r.Context(), "orders.export")` —
  проверяют разрешение текущего пользователя.
- `flint.PanelURL(r, "/orders")` и `flint.PanelMutationURL(r, "/orders/1/approve")` —
  формируют корректные ссылки с учётом `BasePath`.
- `flint.EditSections(r, "orders", id, "billing", "delivery")` — загружают
  независимые секции формы ресурса для кастомной страницы.

Полный список всех публичных пакетов и сигнатур доступен в
[английском справочнике Go API](../go-api.md) и
[индексе пакетов](../../reference/packages.md).
