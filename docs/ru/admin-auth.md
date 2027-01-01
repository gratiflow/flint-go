# Независимый вход, MFA и SSO

Если у проекта нет собственного входа или нужно полностью изолировать учётные
записи и сессии администраторов от пользователей основного сайта, подключите
модуль `adminauth.Module(cfg...)`.

## Базовое включение

Передайте в `IndependentAuthPanel` файловую систему клиента, например
`flintreact.FS()` из `github.com/gratiflow/flint-go-assets/react`.

<!-- source: testdata/docs/guides/guides.go | func IndependentAuthPanel -->
```go
func IndependentAuthPanel(clientFS fs.FS) *flint.Panel {
    return flint.New(flint.Config{
        Client:   flint.React,
        ClientFS: clientFS,
        BasePath: "/admin",
    }, flint.Shell(
        adminauth.Module(adminauth.Config{
            Security: adminauth.SecurityConfig{
                MFA: adminauth.MFARequired,
            },
        }),
        access.Module(access.Config{Administrators: true}),
    )...)
}
```

После подключения выполните миграции и создайте первого владельца из консоли:

```sh
go run . migrate
go run . flint:admin:create owner@example.test
```

## Безопасность гостевых экранов и сессий

- Сессии администраторов привязаны к собственному cookie и не пересекаются с
  пользовательской сессией сайта.
- Все гостевые экраны (вход, первичная регистрация, MFA TOTP/email, recovery-коды,
  сброс пароля, принятие приглашения) рендерятся через общий `views/app.html` и
  Inertia-компонент `GuestPage` в React/Vue.
- Чувствительные данные (CSRF-токен, QR-секрет, коды восстановления, токен
  приглашения) передаются только в приватном блоке инициализации документа и
  никогда не попадают в Inertia props или историю браузера.
- Кастомный guest-layout подключается через реестр слотов и получает только
  готовое содержимое дочернего слота (`children`), без доступа к данным формы.
- Для исходящих писем аутентификации используйте `authmail.Laravel("smtp")`,
  `authmail.Laravel("resend")`, `authmail.Laravel("ses")`,
  `authmail.SMTP(cfg)` / `authmail.SMTPFromEnv(env)`,
  `authmail.FromConfig(smtpTransport)` или `authmail.Transport(from, smtpTransport)`.
  `authmail.Laravel("smtp")` автоматически считывает `MAIL_HOST`, `MAIL_PORT`,
  `MAIL_USERNAME`, `MAIL_PASSWORD` и `MAIL_ENCRYPTION` (`tls` на 465,
  `starttls` на 587 или plain для Mailpit) через `authmail.NewSMTPTransport`.
  Сетевые ошибки и ответы `4xx` до команды `DATA` возвращают `authmail.ErrRetry`
  для безопасного повтора в outbox; обрыв после `DATA` возвращает
  `authmail.ErrUnknown`. Логирующие транспорты (`mail.LogTransport`) отклоняются.
- Не забывайте запускать приложение через `panel.Run(options)` (или
  `panel.RunServerRuntime`): при прямом `laravel.Run` без серверного рантайма
  Flint запишет явную диагностическую ошибку и покажет её в `flint:doctor`.

## Опциональное хеширование паролей (`bcrypt` и `Argon2id`)

По умолчанию (`adminauth.Config.PasswordHasher == nil`) независимые учётные
записи используют нативный драйвер `go.laravel.com/hash` (`$2y$` bcrypt с
`BCRYPT_ROUNDS`).

Начиная с `v1.0.0-rc.2`, можно явно подключить `adminauth.PasswordHasher`
(например, через `adminauth.PasswordHasherFromEnv()` с переменной
`FLINT_PASSWORD_HASH=bcrypt|argon2id` и опциональными `FLINT_ARGON2_MEMORY`,
`FLINT_ARGON2_TIME`, `FLINT_ARGON2_THREADS`):

- при входе автоматически распознаются и проверяются оба формата: bcrypt
  (`$2a$`/`$2b$`/`$2y$`) и PHC Argon2id (`$argon2id$v=19$m=...,t=...,p=...`);
- после успешного входа устаревший хеш прозрачно перехешируется в целевой
  алгоритм без сброса активных сессий и без принудительного сброса паролей
  при переносе существующей базы;
- при удалении опции `PasswordHasher` панель возвращается к стандартному
  драйверу `go.laravel.com/hash` без конфликтов по переменным окружения.

## Двухфакторная аутентификация (MFA) и аварийное восстановление

Поддерживаются приложения-аутентификаторы (TOTP), коды по email и одноразовые
коды восстановления. Если сайт использует собственный вход через
`auth.Session[U]`, вместо `adminauth.Module` подключите
[`flint.TwoFactor[U]`](host-application.md#двухфакторная-аутентификация-хоста-flinttwofactoru)
и `flint.TwoFactorChallenge[U]`:

| Режим | Модуль | Хранилище | Возможности |
| --- | --- | --- | --- |
| Независимая админка | `adminauth.Module(...)` | `flint_admin_factors` + хэши в `flint_admin_codes` | TOTP + email OTP, `MFAOptional` / `MFARequired`, восстановление владельца, SSO |
| Хост-сессия приложения | `flint.TwoFactor[U](...)` | Зашифрованное поле `users.two_factor` (`go.laravel.com/auth`) | TOTP + 8 кодов восстановления, опциональный gate `Required: true`, `flint.TwoFactorChallenge[U]` |

Оба режима равноправны и взаимно исключают друг друга в рамках одной панели
(при конфликте запуск отклоняется fail-closed).

Подключите `apitokens.IndependentModule`, чтобы администраторы могли
[выпускать свои токены](resource-api.md). Задайте конкретные разрешения и
конечные сроки. Хранилище содержит данные для проверки и метаданные.
Смена версии безопасности аккаунта делает прежние токены недействительными.

Для просмотра, фильтрации, отзыва и очистки `personal_access_tokens`
пользователей приложения прямо из независимой админки подключите
`apitokens.AdminModule(...)` (или опцию пресета `flint.WithAPITokenManagement(...)`);
подробнее — в [Персональные API-токены (`apitokens`)](host-application.md#персональные-api-токены-apitokens).

Если администратор независимой панели потерял доступ к устройству, оператор с
доступом к серверу может посмотреть список аккаунтов и сбросить MFA с
немедленным отзывом всех активных сессий:

```sh
go run . flint:admin:list
go run . flint:admin:mfa:reset staff@example.test
go run . flint:admin:password staff@example.test
```

## Подключение SSO (OIDC и AuthHub)

Внешние провайдеры вынесены в отдельные Go-модули
`github.com/gratiflow/flint-go/integrations/oidc` и
`github.com/gratiflow/flint-go/integrations/authhub`. Передайте один или несколько
провайдеров в `IndependentAuthConfig.Providers`:

```go
adminauth.Config{
    Security: adminauth.SecurityConfig{MFA: adminauth.MFARequired},
    Providers: []adminauth.SSOProvider{
        {Key: "work", Label: "Корпоративный SSO", Adapter: oidcAdapter},
    },
}
```

Привязка внешнего аккаунта выполняется явно; совпадение email само по себе не
даёт доступа в панель.

### Строгий вход только через SSO (`SignInSSOOnly`) и единый выход

Задайте `SignInMode: adminauth.SignInSSOOnly` в `adminauth.Config`, если все
администраторы должны входить исключительно через SSO:

```go
adminauth.Config{
    SignInMode:   adminauth.SignInSSOOnly,
    LogoutMode:   adminauth.LogoutChoice,
    Providers:    []adminauth.SSOProvider{{Key: "work", Label: "Корпоративный SSO", Adapter: oidcAdapter}},
    OwnerSSO:     &adminauth.SSOIdentity{Provider: "work", Issuer: issuerURL, Subject: ownerSub},
    AuthorizeSSO: verifyAllowedSSOUser,
}
```

- При старте требуется минимум один провайдер; парольные маршруты входа и сброса
  отключены, а все прежние парольные HTTP- и Realtime-сессии без SSO-доказательства
  сразу отвергаются.
- Первый владелец создаётся без автопривязки по email — через `/auth/register` с
  `FirstAdminSetupToken` и свежим входом SSO либо через явный пин `OwnerSSO`;
  приглашения принимаются через свежую проверку SSO (`AcceptSSO`).
- Выпуск ключей MCP и привязка второго провайдера подтверждаются свежим SSO
  re-auth. Хук `AuthorizeSSO` позволяет дополнительно ограничивать `issuer`,
  `subject` и клеймы.
- `LogoutMode` выбирает локальный выход (`adminauth.LogoutLocal`), выход с
  провайдером (`adminauth.LogoutProvider`) или выбор пользователя
  (`adminauth.LogoutChoice`, опирается на `adminauth.SSOWithLogout`). В
  `integrations/authhub` поддерживаются `CAFile` и `PostgresSchema`, а в
  `integrations/oidc` — `CAFile` / `RootCAs`.

### Два отдельных хранилища SSO

Создайте свой экземпляр `authhub.Provider` для каждой регистрации.
В `authhub.Config.Connection` укажите имя подключения из
`config.Database.Connections` Laravel, например `staff` или `partners`.
Используйте разные базы или разные схемы PostgreSQL. Два имени для одних
таблиц не изолируют данные. В Laravel Go v0.7.0 адаптер выбирает
`db.From(db.Connection(ctx, name)).Writer()` и при миграции, и при работе.
Если имя неизвестно, операция завершится ошибкой. Адаптер считывает настройки
провайдера при первом обращении и повторяет попытку после сбоя.

Имя подключения и `PostgresSchema` определяют имена миграции и cookie.
Локальный выход очищает cookie только выбранного провайдера. Сессия сайта
и другой провайдер продолжают работать. Пустое поле `Connection` сохраняет
прежние имена. При смене хранилища сессии автоматически не переносятся.
Мигратор приложения ведёт собственный журнал. Записи в разных пулах
фиксируются отдельно. После сбоя восстановите подключение и повторите миграцию.

### Проверка существующего хранилища AuthHub в PostgreSQL

Если задан `PostgresSchema`, адаптер создаёт таблицы SSO в выбранной схеме
и восстанавливает исходный `search_path` транзакции до того, как Laravel
запишет миграцию в журнал приложения. Журнал может находиться вне `public`.

В версии адаптера `v0.1.0-rc.5` миграция могла завершиться ошибкой `42P01`
или попасть в одноимённую таблицу `migrations` в схеме SSO. Перед повторным
запуском проверьте журнал приложения и, если он существует, журнал в схеме
SSO. Явно укажите схему каждой таблицы. Ищите запись
`2026_12_04_010009_flint_authhub_store` или имя, которое зарегистрировало
приложение (например, с суффиксом `_admin`). Если запись отсутствует или
дублируется, перед сверкой журналов проверьте, где находятся таблицы
`sso_example_sessions` и `sso_example_logins`. Адаптер не переносит сессии
и не исправляет старые записи автоматически.

## Приглашения администраторов и профили сотрудников

Выдача одноразовых приглашений поверх нативных Laravel Go Workflows,
кастомные поля профиля (`profile.FieldsFromForm`) и одноразовые коды
подтверждения (`otp`) разобраны в отдельной главе
[Приглашения, профили и OTP](admin-invitations-and-profiles.md).
