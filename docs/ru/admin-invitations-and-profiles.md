# Приглашения администраторов, профили сотрудников и OTP

Этот раздел объединяет три связанных сценария управления учётными записями:
онбординг новых администраторов через Laravel Workflows, расширение профиля
сотрудника (`ProfileEditor` и `StaffProfiles`) и одноразовые коды подтверждения
(`github.com/gratiflow/flint-go/otp`).

## Приглашения администраторов на Laravel Workflows

Для независимой аутентификации (`adminauth.Module`) приглашения выключены по
умолчанию и включаются явно через `adminauth.Config{Invitations: true}`. Для
работы приглашений нужны `access.Module(...)`, почтовый транспорт в
`Security.Mail`, `flint.Settings()`, хранилище сценариев
`WORKFLOW_STORE=database` и выполненные миграции (`go run . migrate --force`):

```go
panel := flint.New(cfg, flint.Shell(
    adminauth.Module(adminauth.Config{
        Invitations: true,
        Security: adminauth.SecurityConfig{
            Mail: authmail.Laravel("resend"), // или authmail.FromConfig(...) / notifyhub.AuthMail(...)
        },
    }),
    access.Module(access.Config{Administrators: true}),
    flint.Settings(),
)...)
```

После включения в разделе «Настройки проекта» (и в группе «Доступ») появляются
два экрана:

- **Приглашения администраторов** — отправка, просмотр и повторная отправка
  приглашений владельцем установки.
- **Восстановление запусков приглашений** — ручное восстановление сохранённых
  приглашений, для которых не стартовал workflow (требует права
  `adminauth.InvitationsRecover` / `admin-invitations:recover`, у встроенного
  владельца это право есть по умолчанию).

Ключевые гарантии безопасности:

- **Безопасность токена:** секретное доказательство приглашения никогда не
  попадает в URL-параметры сервера или журнал workflow (передаётся через
  фрагмент браузера и проверяется по хешу).
- **Атомарное принятие:** принятие приглашения создаёт **обычного** участника
  панели (никогда не владельца и без автоматического создания активной сессии —
  сотрудник проходит стандартный вход и MFA).
- **Восстановление незавершённых приглашений из CLI:** если процесс прервался,
  запустите штатную команду Artisan (с флагом `--isolated` при работе в
  кластере с общими блокировками):

```sh
go run . flint:invitations:recover --isolated
```

При использовании [встроенных воркеров](background-operations.md#встроенные-воркеры-в-процессе-http-сервера)
Flint проверяет приглашения и запуски Laravel Workflow сразу при старте сервера.
Для теста восстановления после перезапуска укажите отдельные пустые тестовые БД
в `FLINT_TEST_EMBEDDED_RECOVERY_POSTGRES_URL` и `FLINT_TEST_EMBEDDED_RECOVERY_MYSQL_URL`.

## Расширение собственного профиля (`ProfileEditor` и `ProfileFieldsFromForm`)

Чтобы сотрудник мог редактировать дополнительные поля своего профиля на
`/admin/settings/profile`, опишите поля с помощью конструкторов `form.*` и
передайте конвертер `profile.FieldsFromForm(...)`:

```go
editor := &profile.Editor{
    Fields: profile.FieldsFromForm(
        form.Text("job_title", "Должность").Hint("Отображается в каталоге команды."),
        form.Text("department", "Отдел"),
    ),
    Load:     loadMyProfile,
    Validate: validateMyProfile,
    Save:     saveMyProfile,
}
```

- Для независимых аккаунтов передайте `Profile: editor` в
  `adminauth.Config`.
- Для хост-логина передайте `Editor: editor` в `profile.Module(profile.Options{...})`.
- Связывайте хранение в своей таблице с парой `(principal.Namespace, principal.Subject)`;
  ID пользователя никогда не принимается из формы.

## Каталог профилей сотрудников (`profile.StaffModule`)

Когда руководителю нужен отдельный справочник с дополнительными полями всех
сотрудников (например, должность, подразделение, внутренний телефон), подключите
модуль `profile.StaffModule(profile.StaffOptions{...})`:

- Секции полей описываются через `profile.SectionFromForm(key, title, form.Text(...), ...)`
  или `[]profile.Section`.
- Права чтения и редактирования каждого поля задаются отдельно через
  `profile.StaffFieldGrants`.
- При конфликте версий Flint заново проверяет права и возвращает актуальные
  значения и разрешения с ответом 409. Если профиль временно недоступен,
  редактор предложит загрузить его повторно. При применении черновика остаются
  только разрешённые локальные правки. Сохранение нужно подтвердить заново.
  При 403 или 404 Flint очищает и закрывает форму.
- После успешного сохранения Flint публикует событие `profile.StaffUpdated`.

## Подтверждение операций по email (`flint/otp` и `authmail`)

Пакет `github.com/gratiflow/flint-go/otp` позволяет подтверждать критичные
действия хоста (смена контактного адреса, подтверждение реквизитов) без
подключения `IndependentAuth`:

1. Выберите транспорт через `authmail.Laravel("resend")`,
   `authmail.Laravel("ses")`, `authmail.FromConfig(smtpTransport)` (подходит и
   для локального Mailpit) или `authmail.Transport(from, smtpTransport)` —
   логирующие транспорты отклоняются.
2. Создайте outbox (`authmail.NewOTP`) и сервис (`otp.New`), указав одинаковые
   `Namespace` и `TablePrefix`, и зарегистрируйте их в `laravel.Options.Packages`.
3. Привяжите код к конкретному субъекту, получателю, назначению и SHA-256
   дайджесту параметров операции через `otp.Binding` — перехват кода для другой
   операции исключён.

Подробности — в [Admin invitations (EN)](../admin-invitations-and-profiles.md),
[Staff profiles (EN)](../admin-invitations-and-profiles.md) и [OTP (EN)](../admin-invitations-and-profiles.md).
