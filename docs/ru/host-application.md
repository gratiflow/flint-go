# Существующий сайт на Laravel Go

Flint проектировался в первую очередь для встраивания в живое приложение на
Laravel Go. Сайт сохраняет свои маршруты, контроллеры, вход, сессии,
валидацию и жизненный цикл `laravel.Options`.

## Подключение оболочки `flint.Shell()`

Установите модули из раздела [Установка](installation.md), сохраните свой
механизм сессионной аутентификации и зарегистрируйте панель с политикой допуска сотрудников:

<!-- source: testdata/docs/guides/guides.go | func HostPanel -->
```go
func HostPanel(clientFS fs.FS, admit func(context.Context, flint.Principal) error, modules ...flint.Module) *flint.Panel {
    return flint.New(flint.Config{
        Client:    flint.React,
        ClientFS:  clientFS,
        BasePath:  "/office",
        LoginURL:  "/staff/sign-in",
        Authorize: admit,
    }, flint.Shell(modules...)...)
}
```

Передайте функции файловую систему клиента, политику допуска и модули сайта.

```go
panel := HostPanel(flintreact.FS(), policies.PanelPrincipal, reports.Module())
return panel.Run(bootstrap.Options())
```

Что происходит на каждом запросе под `/office`:

1. **Гость** без сессии получает редирект на `LoginURL` (`/staff/sign-in`).
   Смена `BasePath` не меняет маршрут входа сайта. После успешного входа можно
   перенаправить сотрудника на `panel.URL("/")`.
2. **Обычный пользователь сайта** (например, клиент интернет-магазина), для
   которого `Authorize(ctx, principal)` вернул `resource.ErrForbidden`,
   получает HTTP 403.
3. **Подтверждённый сотрудник** попадает в панель и видит только разрешённые
   разделы, виджеты и маршруты.

`flint.Shell()` не создаёт таблиц в БД и включает только базовую оболочку
(дашборд, сайдбар, хлебные крошки, поиск по навигации). Чтобы добавить CRUD по
моделям, подключите `flint.CRUD(...)` или начните с `flint.StandardModules()`.

![Дашборд минимального хост-приложения](../host-dashboard-react.png)

## Объявление модуля раздела в одном месте

Обычные обработчики Laravel Go подключаются через `flint.Module`:

```go
func Module() flint.Module {
    const id = "reports.sales"
    return flint.Module{
        ID: id,
        Navigation: []flint.Navigation{
            flint.MenuGroup("reports", "Отчёты"),
        },
        Routes: flint.Prefix("/sales",
            flint.Get("/", index).Name("office.sales").Renders(flint.InfoPage).
                Menu(id, "Продажи").Under("reports").Icon("document"),
            flint.Get("/{id}/totals", totals).API(),
        ).Policy(viewSales),
        Widgets: []dashboard.Widget{
            dashboard.Actions("shortcuts", "Быстрые ссылки").Items(
                dashboard.Link(id, "Продажи"),
            ),
        },
    }
}

func index(r *web.Request) *web.Response {
    return flint.Info(r, "", "Выберите период отчёта.")
}
```

Ключевые свойства такой декларации:

- `Policy(viewSales)` одновременно защищает прямой URL, скрывает пункт меню и
  группу `reports` (если внутри не осталось видимых пунктов), убирает ссылку из
  поиска и виджета на дашборде.
- `Name("office.sales")` регистрирует обычный именованный маршрут Laravel Go —
  из кода основного сайта можно ссылаться на него через `urls.Route(r, "office.sales")`.
- `API()` отдаёт чистый ответ обработчика (JSON, файл) без обёртки Inertia, но с
  полным сохранением допуска, политик, middleware и CSRF.

## Сохранение собственного `laravel.Run`

Если хост сам управляет `laravel.Run(options)`, просто добавьте панель в список
пакетов:

```go
options := bootstrap.Options()
options.Packages = append(options.Packages, panel)
laravel.Run(options)
```

Если включены фоновые сервисы панели (`access.Module`, почтовая очередь
независимого входа или SSO), предпочтительнее `panel.Run(options)` либо вызов
`panel.RunServerRuntime` поверх `app.Serve` ([подробнее о жизненном цикле](modules-and-slots.md#жизненный-цикл-и-panelrun)).

## Кэширование проверок в рамках запроса

Чтобы политика списков не опрашивала БД на каждую строку, используйте
`laravel.OnceFor(loadStaff)` по паре `(principal.Namespace, principal.Subject)`:
справочник загрузится один раз на HTTP-запрос, а проверка доступа по каждой
записи останется независимой.

Если в приложении больше 20 CRUD-моделей, разделяйте регистрации ресурсов по
доменным Go-пакетам и ограничивайте параллельность сборки на небольших VPS —
подробнее в разделе [Масштабирование панелей с большим числом ресурсов](resources.md#масштабирование-панелей-с-большим-числом-ресурсов).

## Двухфакторная аутентификация хоста (`flint.TwoFactor[U]`)

Если пользовательская модель `models.User` реализует
`auth.TwoFactorAuthenticatable` и хост использует `auth.Session[models.User]{}`,
подключите `flint.TwoFactor[models.User](...)` (или пресетную опцию
`flint.WithTwoFactor[models.User](...)` для `BaseModules` / `FullModules`),
чтобы управлять 2FA прямо в разделе **Настройки → Двухфакторная аутентификация**:

```go
panel := flint.New(cfg, flint.BaseModules(
    flint.WithTwoFactor[models.User](flint.TwoFactorConfig{
        Required: false, // true — обязательная настройка 2FA перед входом в панель
    }),
)...)
```

Для хостового маршрута `"two-factor.challenge"` можно использовать готовые
брендированные обработчики `flint.TwoFactorChallenge[U]`:

```go
challenge := flint.TwoFactorChallenge[models.User](panel, flint.TwoFactorChallengeOptions{
    RedirectTo: panel.URL("/"),
    LoginURL:   "/login",
})
route.Middleware(auth.RedirectIfAuthenticated{}).Group(func(guest *routing.Router) {
    guest.Get("/two-factor-challenge", challenge.Show).Name("two-factor.challenge")
    guest.Post("/two-factor-challenge", challenge.Submit)
})
```

- Чувствительные действия подтверждают текущий пароль прямо в форме через
  нативный `auth.ConfirmPassword`.
- QR-код (PNG data URL без встроенного SVG), ручной Base32-ключ и резервные
  коды рендерятся только на document-boundary экранах
  (`Cache-Control: private, no-store`, `Referrer-Policy: no-referrer`) и
  никогда не попадают в Inertia props или историю браузера.
- `flint.TwoFactor[U]` предназначен только для host-auth; одновременное
  подключение с `adminauth.Module` отклоняется fail-closed на старте (у
  независимой аутентификации есть собственный MFA).

### Замена потерянного устройства

Укажите существующий локальный маршрут, например `/account/recover`, в
поле `RecoveryURL` у `flint.TwoFactorConfig` и `flint.TwoFactorChallengeOptions`.
В стартере задайте `FLINT_HOST_2FA_RECOVERY_URL`. Приложение должно проверить
владельца и сохранить старый фактор до подтверждения нового. Если такого
сценария нет, оставьте адрес пустым. Не передавайте в адресе секрет,
строку запроса или фрагмент.

Когда останется два резервных кода или меньше, в настройках второго фактора
нажмите **Перевыпустить резервные коды** и сразу сохраните новый набор.
[Обработчик стартера](../../examples/starter/bootstrap/factor_notifications.go)
после фиксации изменения отправляет личное уведомление. Ему нужны только
идентификатор владельца и тип изменения. См. [лимиты пароля и кода](admin-auth.md#ограничения-входа-и-проверки-кода).

### Вход после сброса пароля

Для работы в браузере используйте сессию. В обработчиках сайта проверьте
входные данные и требования к новому паролю до вызова функций из примера.
Они используют пакеты `go.laravel.com/auth` и `go.laravel.com/web`.
Для обычного входа вызовите `signInWithPassword`. Если сайт сразу выполняет
вход после сброса пароля, передайте токен сброса и новый пароль
в `signInAfterReset[models.User]`.

<!-- source: host_login_test.go | func signInWithPassword | func signInAfterReset -->
```go
func signInWithPassword(r *web.Request, email, password string) *web.Response {
    if err := auth.Attempt(r, email, password, false); err != nil {
        return web.Fail(err)
    }
    return web.Redirect("/admin")
}

func signInAfterReset[U auth.TwoFactorAuthenticatable](r *web.Request, email, token, password string) *web.Response {
    user, err := auth.ResetPassword[U](r, email, token, password)
    if err != nil {
        return web.Fail(err)
    }
    if err := auth.LoginWithTwoFactor(r, user, false); err != nil {
        return web.Fail(err)
    }
    return web.Redirect("/admin")
}
```

Сохраните `web.Fail` в обоих обработчиках. Если у пользователя включён
второй фактор, Laravel перенаправит его на маршрут `two-factor.challenge`.
На JSON-запрос придёт HTTP 200 с `{"two_factor":true}`. Пользователь пока
остаётся гостем. Откройте панель только после успешной проверки кода.
Такое же правило действует при прямом входе после проверки личности на сайте.
Для клиентов API выдавайте персональные токены с ограниченными правами.
Потерянный токен отзывайте отдельно от завершения браузерных сессий.

### Проверка адресов ресурсов сайта и панели

Если сайт на Laravel Go v0.7.0 использует плагин Vite, задайте `ASSET_URL`
и при сборке сайта, и в окружении работающего Go-процесса.

```sh
ASSET_URL=https://cdn.example.test/site npm run build
```

Задайте `ASSET_URL=https://cdn.example.test/site` в окружении сервера
и перезапустите приложение. Загрузите содержимое `public/build` в
`/site/build` на CDN. Сохраните манифест на сервере приложения и разрешите
на CDN запросы с домена сайта. На вкладке Network браузера проверьте, что
скрипт и стили сайта загружаются с `https://cdn.example.test/site/build/assets/`.

Для готового клиента [шаблон панели](../../views/app.html) вызывает
`vendorAsset` и использует адрес из запроса. Для страницы
`https://staff.example.test/admin` проверьте адреса
`https://staff.example.test/vendor/flint/app.js?id=…` и
`/vendor/flint/style.css?id=…`. Панель с собственными точками входа Vite
использует теги Vite. [Исполняемые примеры](../../host_login_test.go)
проверяют полученный HTML и оба способа входа. Запустите их из корня проекта.

```sh
go test -count=1 -run '^(TestHostPasswordAndResetSignIn|TestHostAndPanelAssetURLs)$' .
```

## Выход на других устройствах и смена пароля

В [стартере](../../examples/starter/bootstrap/host_security.go) с
`FLINT_INDEPENDENT_AUTH=false` откройте **Настройки → Пароль и сеансы**.
Введите текущий пароль и нажмите **Выйти на других устройствах**.
`auth.LogoutOtherDevices` сохраняет текущий сеанс и личные API-токены.
Список устройств появится, только если его передаёт приложение. Выход у
провайдера SSO вынесен в отдельное действие. Какие сеансы завершатся,
определяет провайдер.

Для смены пароля введите текущий и новый пароли. Кнопка **Сменить пароль**
оставляет API-токены действующими. Если подключён модуль токенов, можно выбрать
**Сменить пароль и отозвать все мои API-токены**. При ошибке отзыва новый
пароль уже действует. Откройте **Управление моими API-токенами** и повторите
только отзыв. Для [независимых администраторов](admin-auth.md) действует
привязка токена к версии безопасности аккаунта.

## Подтверждение перед важным действием

По умолчанию [проверка в стартере](../../examples/starter/bootstrap/recent_confirmation.go)
выключена. Задайте `FLINT_CONFIRMATION_WINDOW=15m`, чтобы проверять изменения
ролей, прав и назначений, удаление администраторов, выгрузку заказов,
скачивание результатов операций и выбранные действия с заказами и остатками.
Через 15 минут понадобится новое подтверждение в разделе
**Настройки → Подтверждение личности**.

В своей панели вызовите `adminauth.RecentConfirmation(15 * time.Minute)`.
Подключите полученный модуль вместе с `flint.Settings()`, а обработчик
проверки добавьте к выбранным маршрутам через `route.WithMiddleware(guard)`.
Для сеанса приложения используется `auth.RequirePassword{Within: 15 * time.Minute}`.
Для независимой панели действует [проверка аккаунта](admin-auth.md#подтверждение-важных-действий).
Если подтверждение отсутствует или устарело, JSON-запрос получит HTTP 423
(`confirmation_required`). Подтвердите личность, проверьте действие и
отправьте его ещё раз. Сервер заново проверит права. Автоматического повтора
записи нет.

## Персональные API-токены (`apitokens`)

В настройках пользователя приложения и в `POST /api/tokens` стартер выдаёт
токены на 30 дней по умолчанию. В настройках можно выбрать 7, 30 или 90 дней,
а в API — любое целое число дней от 1 до 90. Явно укажите права в `scopes`.
Для совместимости запрос к API без этого поля получает только
`profile:read`, а пустой список отклоняется. Для `*` отдельно включите
`FLINT_API_TOKENS_ALLOW_WILDCARD`, для бессрочного токена с `days: 0` —
`FLINT_API_TOKENS_ALLOW_NO_EXPIRY`. Эти параметры влияют только на новые
токены пользователей приложения.

Когда хост-приложение Laravel Go включает `m.Tokens = true` и применяет
миграцию `auth.CreateTokensTable` (`personal_access_tokens`), подключите
опциональный пакет `github.com/gratiflow/flint-go/apitokens`:

```go
panel := flint.New(cfg, flint.BaseModules(
    flint.WithAPITokens[models.User](apitokens.Config{
        Scopes: []apitokens.Scope{
            {Key: "profile:read", Label: "Чтение профиля"},
            {Key: "catalog:read", Label: "Чтение каталога"},
            {Key: "catalog:write", Label: "Изменение каталога"},
        },
    }),
)...)
```

Чтобы дополнительно включить админский экран (**Настройки → Настройки проекта → API-токены пользователей**),
подключите `access.Module(...)` (проверяет права `apitokens.View`, `apitokens.Revoke`, `apitokens.Prune`)
либо передайте явную политику `ManagementConfig.Authorize`:

```go
panel := flint.New(cfg, flint.BaseModules(
    flint.WithAPITokens[models.User](apitokens.Config{
        Scopes: []apitokens.Scope{
            {Key: "profile:read", Label: "Чтение профиля"},
            {Key: "catalog:read", Label: "Чтение каталога"},
        },
        Management: &apitokens.ManagementConfig{
            PruneAfterHours: 24,
            ResolveOwners:   resolveOwners, // опциональная батчевая подгрузка владельцев
            SearchOwners:    searchOwners,  // опциональный поиск владельцев по email/имени
            Authorize:       authorizeTokenAdmin,
        },
    }),
)...)
```

Возвращайте из `SearchOwners` ID владельцев в том виде, в котором они
хранятся в БД. Flint убирает пробелы по краям и передаёт первые 200 разных
непустых ID одним списком параметров. Для текстового `user_id` фильтр и
отзыв токенов владельца `13` не затрагивают `013`. Для числового ID
используйте десятичную запись без ведущих нулей.

- **Личный экран (host-auth)**: **Настройки → Личные настройки → API-токены**
  (`/settings/api-tokens`). Выпуск токена требует подтверждения текущего пароля
  через `auth.ConfirmPassword`; открытый текст токена отдаётся только один раз
  в JSON-ответе (`Cache-Control: private, no-store`, `Referrer-Policy: no-referrer`)
  и никогда не попадает в Inertia props или историю браузера.
- **Fail-closed allowlist разрешений**: если список `Scopes` пуст и не указано
  `AllowWildcard: true`, запуск панели отклоняется с ошибкой.
- **Админское управление (оба режима — `host-auth` и `adminauth`)**:
  **Настройки → Настройки проекта → API-токены пользователей**
  (`/settings/user-api-tokens`, с опцией `ShowInNavigation: true` для выноса в
  сайдбар). Поддерживает просмотр метаданных, поиск/фильтрацию, отзыв одного
  токена, отзыв всех токенов пользователя и очистку просроченных (`prune`) под
  правами `apitokens.View`, `apitokens.Revoke`, `apitokens.Prune` (или через
  `ManagementConfig.Authorize` без `access.Module`). Секреты не читаются и
  токены от чужого имени не выпускаются.
- В независимой панели (`adminauth.Module`) используйте `apitokens.AdminModule`
  (или `flint.WithAPITokenManagement`).

Для выпуска личных токенов независимых администраторов подключите
`apitokens.IndependentModule` или `flint.WithIndependentAPITokens`.
Отдельная таблица и экран `/settings/admin-api-tokens` используют права
`apitokens.AdminView`, `apitokens.AdminRevoke` и `apitokens.AdminPrune`.
Сохраните `AdminModule`, если управляете и токенами пользователей сайта.
См. [REST API и проверку токенов](resource-api.md).

## Когда добавлять роли (`access.Module`)

На старте достаточно собственной политики `Authorize` и `.Policy(...)`. Когда
появится потребность управлять ролями и правами прямо из интерфейса админки,
подключите [модуль ролей и прав](access.md) и переведите маршруты на `.Can("sales.view")`.
