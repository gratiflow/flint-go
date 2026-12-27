# Конфигурация

Поведение панели задаётся структурой `flint.Config` при вызове `flint.New(cfg, modules...)`.
Всегда используйте именованные поля структуры, чтобы будущие опциональные поля
не ломали сборку.

## Основные поля `flint.Config`

```go
cfg := flint.Config{
    Client:          flint.React,                  // flint.React (по умолчанию) или flint.Vue
    ClientFS:        flintreact.FS(),              // предсобранный flint-go-assets или os.DirFS("flint-ui/react/dist")
    Vite:            vite.New("flint-ui/react"),   // опционально: HMR в APP_ENV=local
    BasePath:        "/office",                    // единый префикс панели (по умолчанию "/admin")
    DisableHomeLink: true,                         // скрывает ссылку «Вернуться в приложение» в оболочке
    LoginURL:        "/staff/sign-in",             // адрес входа сайта (в режиме хост-логина)
    Authorize:       authorizeStaff,               // политика допуска подтверждённого Principal
    TablePrefix:     "flint_",                     // префикс служебных таблиц Flint (зафиксируйте до миграций)
    Observer:        telemetry.NoopObserver{},     // или *telemetry.Monitor для метрик HTTP, воркеров и recovery
}
```

### Доверенные обратные прокси (`flint.ConfigureTrustedProxies`)

При работе за Traefik или другим обратным прокси используйте публичный хелпер
`flint.ConfigureTrustedProxies`:

```go
cfg := flint.ProxyConfigFromEnv(os.Getenv("TRUSTED_PROXIES"), false)
if err := flint.ConfigureTrustedProxies(&options.Middleware, cfg); err != nil {
    return err
}
```

- Пустое значение выбирает `flint.ProxyOff` (прямое подключение).
- Значение `"dokploy-traefik"` выбирает `flint.ProxyDokploy` (резолвит алиас в
  единственный приватный IP; при `FailOnLookupError: true` ошибка DNS остановит
  старт, иначе запишется предупреждение).
- Список IP/CIDR через запятую или пробел выбирает `flint.ProxyExplicit`.
- Поле `cfg.TrustedHeaders` позволяет ограничить список доверенных forwarded-заголовков
  (`Middleware.TrustedHeaders`); если оставить пустым, используются значения по
  умолчанию Laravel Go.

### Типизированные страницы настроек (`flint.TypedSettingsPage`)

Чтобы добавить страницу настроек приложения в раздел «Настройки проекта» со
стандартными полями (включая `fields.Password` с сохранением секрета при пустом
вводе) и оптимистичной проверкой `revision`, используйте `flint.TypedSettingsPage[T]`:

```go
type AISettings struct {
    Model  string `json:"model"`
    APIKey string `json:"api_key"`
}

aiSettings := flint.TypedSettingsPage(flint.TypedSettingsConfig[AISettings]{
    ID:         "app.settings.ai",
    Path:       "/settings/ai",
    Title:      "ИИ-помощник",
    StorageKey: "ai.assistant",
    Permission: "settings.ai.manage",
    Fields: []flint.Field{
        fields.Text("model", "Модель", fields.Required()),
        fields.Password("api_key", "API-ключ"),
    },
})
```

Передайте `StorageKey` (и опционально `Defaults`), чтобы хранить настройки в
встроенной таблице `typed_settings` с ревизиями, либо свои `Load` / `Save` с
ошибкой `flint.ErrSettingsConflict` при конкурентном изменении.

### Единый префикс (`BasePath`)

Все маршруты панели, ссылки навигации, ассеты и (в независимом режиме)
маршруты входа строятся от `BasePath`:

- Пустое значение означает `/admin`.
- Смена префикса на `/office` переносит все маршруты панели, не затрагивая
  маршруты основного сайта и не расширяя область действия cookie независимой
  сессии.
- Внутри обработчиков стройте ссылки через `flint.PanelURL(r, "/orders")` или
  `flint.To(r, "route.name", ...)` вместо ручной склейки строк.

### Источник клиентских ассетов (`ClientFS` и `Vite`)

Flint поддерживает три режима загрузки фронтенда:

1. **Предсобранный клиент (без Node.js):** импортируйте
   `github.com/gratiflow/flint-go-assets/react` или `.../vue` и передайте
   `ClientFS: flintreact.FS()`.
2. **Свой собранный клиент:** укажите `ClientFS: os.DirFS("flint-ui/react/dist")`
   или встроенный `embed.FS` с содержимым `dist/` (где лежит `flint-manifest.json`).
3. **Локальная разработка с Vite HMR:** в `APP_ENV=local` передайте
   `Vite: vite.New("flint-ui/react")` и запустите `npm run dev` внутри клиентского каталога.
   Пока активен `hot`-файл Vite, Flint запускается даже без собранного `dist/`.
   В продакшене режим HMR всегда выключен (fail-closed).

### Локализация интерфейса (`flint.Locale`)

По умолчанию панель поддерживает английский (`en`) и русский (`ru`) языки.
Русский словарь на клиенте загружается лениво отдельным чанком, поэтому
англоязычные пользователи не скачивают его на холодном старте.

Чтобы ограничить список языков (включая экран входа `GuestPage`) или
переопределить отдельные строки с сервера, подключите модуль `flint.Locale`:

```go
panel := flint.New(cfg,
    flint.Locale(flint.LocaleOptions{
        Default: "ru",
        Supported: []flint.LocaleSpec{
            {Code: "ru", Label: "Русский", ShortLabel: "RU"},
            {Code: "en", Label: "English", ShortLabel: "EN"},
        },
        Messages: map[string]map[string]string{
            "ru": {"Dashboard": "Обзор"},
        },
    }),
    flint.Dashboard(),
)
```

Если в `Supported` указан только один язык, переключатель языков на экране
входа автоматически скрывается. На Laravel Go `v0.5.0+` Flint также загружает
переводы приложения из стандартных файлов `lang/*.json` через
`go.laravel.com/lang`; явные ключи из `LocaleOptions.Messages` перекрывают
встроенный словарь. Для добавления собственных SVG-иконок с сервера передайте
их в `flint.Config{Icons: map[string]flint.IconSpec{...}}`.

### Настройки интерфейса, оформление проекта и версия

По умолчанию `flint.Shell()` не включает разделы настроек и не создаёт таблиц в
БД. Подключите нужные модули настроек явно:

```go
panel := flint.New(cfg, flint.Shell(
    adminauth.Module(),
    access.Module(access.Config{Administrators: true}),
    flint.Settings(),
    flint.PersonalTheme(),
    flint.Locale(),
    flint.Workspace(),
    flint.ProjectAppearance(nil),
    flint.Version(),
)...)
```

- `flint.Settings()` открывает общий экран настроек.
- `flint.PersonalTheme()` и `flint.Locale()` добавляют переключение темы и
  языка в «Личные настройки → Интерфейс».
- `flint.Workspace()` добавляет в тот же экран блок «Мой интерфейс» (размер
  текста и плотность интерфейса), а также сохранение видов таблиц и виджетов.
- `flint.ProjectAppearance(authorize)` добавляет раздел «Настройки проекта →
  Оформление проекта» (палитра, бренд, типографика). При подключённом
  `access.Module(...)` передача `nil` делегирует проверку прав на редактирование
  встроенному RBAC (владельцы получают право автоматически); без `access.Module`
  передайте явную функцию `func(context.Context, flint.Principal) error` (при
  `nil` без `access.Module` редактирование запрещено по принципу fail-closed).
- `flint.Version()` показывает версию установленного модуля Flint в футере.

После включения этих модулей примените миграции (`go run . migrate --force`).
Полная таблица соответствия разделов настроек и модулей приведена в разделе
[Модули, жизненный цикл и слоты](modules-and-slots.md#встроенные-опциональные-модули-и-разделы-настроек).

### Диагностика перед деплоем (`flint:doctor`)

Проверьте конфигурацию, миграции, подключения к БД, манифест ассетов и
готовность модулей одной командой:

```sh
go run . flint:doctor --strict --json
```

Команда возвращает структурированный отчёт по проверкам (`ok`, `warn`, `fail`)
и метаданные сборки (`goModuleVersion`, `sdkVersion`, `sdkFingerprint`,
`contract`, `capabilities`, `verifiedAssets`). Подробнее — в [справочнике CLI](cli.md).
