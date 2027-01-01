# Модули, жизненный цикл и слоты интерфейса

Вся панель в Flint собирается из независимых модулей `flint.Module`. Каждый
модуль явно объявляет свои маршруты, пункты меню, ресурсы, виджеты, слоты,
миграции и серверные сервисы. Отключение модуля убирает его маршруты и ссылки
из интерфейса, не удаляя сохранённые таблицы и данные.

## Состав `flint.Module`

| Поле модуля | Что добавляет |
| --- | --- |
| `ID` | Уникальный стабильный идентификатор модуля (например `"billing.reports"`). |
| `Requires` | Список ID других модулей, без которых запуск панели завершится ошибкой. |
| `Routes` | Панельные маршруты (`flint.Prefix`, `flint.Get`, `flint.GetGrid`, `flint.GetForm`, `flint.Post`). |
| `Navigation` | Группы и пункты бокового меню (если не заданы прямо на маршруте через `.Menu(...)`). |
| `Resources` | Вклад дополнительных `flint.Registration` в общий `flint.CRUD()`. |
| `ResourcePatches` | Расширение существующих ресурсов через `flint.ExtendResource[T]`. |
| `Widgets` | Виджеты дашборда (`dashboard.Metric`, `dashboard.Chart`, `dashboard.Actions`). |
| `Slots` / `Share` | Позиции для клиентских слотов и передача авторизованных данных через `flint.ShareSlot`. |
| `NavigationBadges` | Динамические счётчики и бейджи на пунктах сайдбара. |
| `Migrations` | Миграции таблиц, принадлежащих этому модулю. |
| `Settings` | Ссылки и контролы в центре настроек (`flint.SettingInterface`, `flint.SettingAppearance`, `flint.SettingSecurity`, `flint.SettingProject`). |
| `Actions` | Глобальные серверные команды модуля (`flint.PanelAction`), автоматически пишущиеся в `Config.Journal`. |
| `DefaultAuthorize` | Единая политика авторизации по умолчанию для ресурсов, виджетов и `PanelActions` модуля. |
| `DoctorChecks` | Собственные диагностические проверки модуля для `flint:doctor`. |

## Пресеты сборки (`BaseModules` и `FullModules`)

- **`flint.Shell(...)` / `flint.StandardModules()`** — минимальная оболочка без лишних таблиц.
- **`flint.BaseModules(opts...)`** — дефолт `flint:install --preset=base`: подключает `CRUD`, `Settings`, `PersonalTheme`, `Locale`, `Workspace`, `ProjectAppearance`, `Version` и `Inbox` (с `flint.WithIndependentAuth()` — также `MFAOptional`, `Access{Administrators: true}` и `RolePreview`). Работает сразу после `migrate` без почты и воркера.
- **`flint.FullModules(opts...)`** — расширяет базовый набор модулями `operations.Module`, `monitor.Queues`, `monitor.Workflows` (с `monitor.AdminInvitationScenario()`) и приглашениями при настроенной почте. Любой модуль можно отключить через `flint.Without*()`, а SQL Inspector включить через `flint.WithSQLInspector(...)`.

В [примере для Laravel Go v0.7.0](../../examples/laravel-driver) пакет
`reports.Cache{}` регистрирует хранилище через `Registrar.CacheStore`.
Приложение выбирает его через `CACHE_STORE=reports` и подключает страницу
вызовом `flint.Shell(reports.Module(loadSummary))`. Для панели с ресурсами
без центра уведомлений используйте `flint.BaseModules(flint.WithoutInbox())`.

Для независимых администраторов укажите зарегистрированный в приложении
почтовый канал. Пример использует пакеты `github.com/gratiflow/flint-go/adminauth`
и `github.com/gratiflow/flint-go/authmail`.

```go
accounts := adminauth.Config{
    Security: adminauth.SecurityConfig{Mail: authmail.Laravel("staff")},
}
modules := flint.FullModules(
    flint.WithIndependentAuth(accounts),
    flint.WithoutQueueMonitor(),
    flint.WithoutWorkflowMonitor(),
)
panel := flint.New(cfg, modules...)
```

При наличии отправителя `FullModules` автоматически включает приглашения.
Добавьте `flint.WithoutInvitations()`, чтобы отключить их автоматическую
настройку и сохранить письма о безопасности. Для работы без почты опустите
отправителя. Отключение мониторов сохраняет фоновые операции. Их можно
отключить отдельно через `flint.WithoutOperations()`.
[Тесты пресетов](../../presets_test.go) сравнивают методы и пути маршрутов
с явной регистрацией модулей.

### Один модуль для двух приложений

[Магазин](../../examples/starter/web/testdata/catalog-hosts/shop/main.go)
и [склад](../../examples/starter/web/testdata/catalog-hosts/warehouse/main.go)
подключают [каталог](../../examples/starter/web/testdata/catalog/module.go)
со своими моделями, подключением и правами. Вместе с `flint.Settings()`
модуль добавляет ссылку «Управление каталогом» через `Setting.PanelPath`.
Путь `/catalog-desk` получает префикс панели. Политика приложения действует
и на ссылку, и на саму страницу. Команда `flint:doctor --json` проверяет
столбцы таблиц `products` и `suppliers` в базе каталога без чтения записей.
Обеим таблицам нужны `id` и числовой столбец `revision`. Для товаров также
нужны `sku`, `title`, `tags`, `price` и `published`, для поставщиков — `vendor_code`.
Магазин и склад фильтруют обе таблицы по `active`. Команда проверяет этот
столбец только у моделей, в которых он объявлен.
Расширения для [React](../../examples/starter/web/testdata/catalog/ui/react/index.mjs)
и [Vue](../../examples/starter/web/testdata/catalog/ui/vue/index.mjs) регистрируют
страницу и редакторы полей в SDK.

Чтобы отключить модуль, удалите его из состава панели, сохранив таблицы.
После повторного подключения данные снова доступны.
[Тест приложения](../../examples/starter/web/testdata/consumer/module_resources_test.go)
проверяет запрет прямых чтений и записей в отключённый ресурс и сохранность
правок после повторной регистрации для обоих клиентов.

## Встроенные опциональные модули и разделы Настроек

`flint.Shell()` подключает только дашборд, сайдбар, хлебные крошки и поиск по
навигации без таблиц в БД. Дополнительные разделы настроек и сервисы
подключаются явно в `flint.New(cfg, modules...)`:

| Раздел или функция | Модуль / конфигурация | Что требует |
| --- | --- | --- |
| Центр настроек | `flint.Settings()` | Базовая навигация `/admin/settings` |
| Личный цветовой режим | `flint.PersonalTheme()` | Миграция (добавляется автоматически) |
| Язык интерфейса | `flint.Locale(...)` | Миграция (по умолчанию `en` и `ru`) |
| Мой интерфейс (размер текста и плотность) | `flint.Workspace(...)` | Миграция персонального рабочего пространства |
| Оформление проекта | `flint.ProjectAppearance(authorize)` | Миграция; с `access.Module(...)` можно передать `nil` (права через RBAC), без `access.Module` передайте явную функцию политики |
| Версия Flint в футере | `flint.Version()` | Ничего дополнительно |
| Предпросмотр роли | `flint.RolePreview()` | `access.Module(...)` |
| Учётная запись и Безопасность | `adminauth.Module(...)` | Миграции `adminauth` (при хост-логине профиль даёт `profile.Module(...)`) |
| 2FA хост-сессии | `flint.TwoFactor[U](...)` / `flint.WithTwoFactor[U]` | `flint.Settings()`, `auth.Session[U]` (несовместим с `adminauth.Module`) |
| API-токены (личные и администрирование) | `apitokens.Module[U](...)` / `apitokens.AdminModule(...)` (`flint.WithAPITokens[U]`, `flint.WithAPITokenManagement`) | `flint.Settings()`; self-service требует `m.Tokens = true` и host-auth, `AdminModule` работает и в `adminauth`, и в host-auth |
| Приглашения администраторов и Восстановление запусков | `adminauth.Module(adminauth.Config{Invitations: true, ...})` | `access.Module(...)`, `Security.Mail`, `WORKFLOW_STORE=database` и `migrate --force` |
| Настройки уведомлений | `inbox.Preferences(...)` | `inbox.Module(...)` (если не указан `Headless: true`) |
| Ключи MCP / Remote MCP-клиенты | `flintmcp.New(...)` / `flintmcp.Remote(...)` | Адаптер `github.com/gratiflow/flint-go/integrations/mcp`, `adminauth.Module`, `access.Module`, `flint.Settings()` |
| Бейджи меню, поиск по записям и виджеты | `flint.NavigationBadges(...)`, `flint.RecordNavigation(...)`, `flint.DashboardWidgets(...)` | Подробнее — в [Меню и хлебные крошки](navigation.md) |

После добавления модулей с хранением данных (`PersonalTheme`, `Locale`,
`Workspace`, `ProjectAppearance`, `adminauth`, `access`, `inbox`) выполните
`go run . migrate --force` и проверьте схему через `go run . flint:doctor --strict --json`.

## Жизненный цикл и `panel.Run`

Модули, которым нужны фоновые процессы (обновление снимков RCU в `Access`,
почтовый воркер `IndependentAuth`, готовность SSO), запускаются автоматически
при старте сервера через `panel.Run(bootstrap.Options())`:

- Консольные команды (`migrate`, `flint:doctor`, генераторы) не запускают
  HTTP-воркеры и не требуют собранного фронтенда.
- Если приложение вызывает `app.Serve` самостоятельно, вызовите идемпотентный
  `panel.InstallOptions(&options)` до `laravel.New(options)` (подключает
  `QueryListener` инспектора и `Observer`) и оберните вызов `app.Serve` в
  `panel.RunServerRuntime(ctx, fn)` — при пропуске этого шага Flint запишет
  явную диагностическую ошибку при первом запросе и покажет её в `flint:doctor`.

## 13 позиций слотов интерфейса и `ShareSlot`

Слоты позволяют встроить собственный React/Vue-компонент в любую стандартную
точку оболочки без переписывания встроенных страниц:

| Константа Go | Позиция в интерфейсе |
| --- | --- |
| `flint.SlotHeader` | Верхняя панель заголовка |
| `flint.SlotSidebar` | Боковая навигация |
| `flint.SlotBreadcrumbs` | Область хлебных крошек |
| `flint.SlotFooter` | Нижний колонтитул оболочки |
| `flint.SlotDashboardBefore` | Над сеткой виджетов дашборда |
| `flint.SlotDashboardAfter` | Под сеткой виджетов дашборда |
| `flint.SlotResourceIndexBefore` | Над таблицей списка ресурса |
| `flint.SlotResourceIndexAfter` | Под таблицей списка ресурса |
| `flint.SlotResourceHeaderActions` | Кнопки рядом с заголовком ресурса |
| `flint.SlotResourceFormBefore` | Над полями формы ресурса |
| `flint.SlotResourceFormAfter` | Под полями формы ресурса |
| `flint.SlotResourceFormAside` | Боковая колонка формы ресурса |
| `flint.SlotResourceDetail` | Внутри карточки просмотра записи |

Объявите слот в модуле и передайте ему безопасные данные через `flint.ShareSlot`:

```go
func AnnouncementBanner() flint.Module {
    return flint.Module{
        ID: "app.announcement",
        Slots: []flint.Slot{
            {ID: "app.banner", Position: flint.SlotDashboardBefore, Order: 10},
        },
        Share: flint.ShareSlot("app.banner", func(_ *web.Request) (inertia.Props, error) {
            return inertia.Props{
                "text": "Плановое обслуживание в субботу с 03:00 UTC.",
            }, nil
        }),
    }
}
```

Передавайте в `ShareSlot` только проверенные и безопасные для текущего зрителя
данные. На клиенте зарегистрируйте компонент под ключом `"app.banner"` в
`flintBuild(..., { slots: { 'app.banner': './slots/Banner.tsx' } })`.

Подробнее о разработке модулей и расширении ресурсов — в [английском гиде по модулям](../modules-and-slots.md)
и [практических рецептах](recipes.md).
