# Опциональные интеграции (`integrations/*`)

Ядро `github.com/gratiflow/flint-go` не тянет внешние провайдеры SSO, облачные
API, протокол TUS или SDK сторонних сервисов. Все восемь адаптеров вынесены в
отдельные независимо версионируемые Go-модули под `integrations/` — подключайте
только то, что реально нужно проекту.

## Карта всех 8 модулей интеграций

| Модуль | Что добавляет | Когда подключать |
| --- | --- | --- |
| `integrations/oidc` | Стандартный OpenID Connect (Authorization Code + PKCE) для `IndependentAuth`. | Корпоративный SSO (Keycloak, Okta, Google Workspace, Azure AD и др.). |
| `integrations/authhub` | Интеграция с сервером AuthHub, ротацией refresh-токенов и live-сессиями. | Единый центр аутентификации и мгновенный отзыв сессий. |
| `integrations/gouploads` | Возобновляемые загрузки по протоколу TUS поверх полей ресурсов. | Крупные видео и файлы (десятки мегабайт — гигабайты). |
| `integrations/mediaresizer` | Транзакционная обработка, ресайз и генерация превью изображений. | Каталоги с автоматически пережимаемыми обложками и галереями. |
| `integrations/notifyhub` | Отправка писем аутентификации и Telegram-уведомлений через шлюз NotifyHub. | Централизованный транспорт уведомлений с квитанциями доставки. |
| `integrations/locks` | Распределённые блокировки поверх Redis (`locker.Store`). | Несколько реплик приложения, `--isolated` команды и синхронизация джоб. |
| `integrations/analytics` | Сбор и отображение отчётов Google Analytics / Search Console с кэшем в БД. | Встроенные маркетинговые и SEO-отчёты без внешних запросов в браузере. |
| `integrations/mcp` | Локальный `stdio` (`flint:mcp`) и Remote OAuth 2.1 MCP-сервер с `Proposals`. | Доступ AI-агентов к разрешённым ресурсам под контролем человека. |

## Установка согласованных версий

Установите ядро и готовые клиенты Flint `v1.0.0-rc.6`. Для адаптеров выполните
только нужные команды. MediaResizer также зависит от GoUploads.

В README модулей AuthHub, OIDC и Locks приведены примеры установки для RC.5.
Для RC.6 используйте команды ниже с версией `v0.1.0-rc.6`, затем перейдите
к настройке по инструкции соответствующего модуля.

```sh
go get github.com/gratiflow/flint-go@v1.0.0-rc.6
go get github.com/gratiflow/flint-go-assets@v1.0.0-rc.6
go get github.com/gratiflow/flint-go/integrations/gouploads@v0.1.0-rc.6
go get github.com/gratiflow/flint-go/integrations/mediaresizer@v0.1.0-rc.6
go get github.com/gratiflow/flint-go/integrations/mcp@v0.1.0-rc.6
go get github.com/gratiflow/flint-go/integrations/analytics@v0.1.0-rc.6
go get github.com/gratiflow/flint-go/integrations/authhub@v0.1.0-rc.6
go get github.com/gratiflow/flint-go/integrations/notifyhub@v0.1.0-rc.6
go get github.com/gratiflow/flint-go/integrations/oidc@v0.1.0-rc.6
go get github.com/gratiflow/flint-go/integrations/locks@v0.1.0-rc.6
```

Добавьте импорты нужных пакетов в приложение и только потом выполните
`go mod tidy`. Проверьте версии командой `go list -m all`.
В [стартере](../../examples/starter/go.mod) используются временные версии
и локальные директивы `replace`. В приложении укажите опубликованные версии.

## Границы и безопасность адаптеров

- **Изоляция зависимостей:** ядро `flint` и `examples/minimal` никогда не
  импортируют внешние SDK (`google.golang.org/api/*`, `go-oidc`, `gouploads`
  и т.д.) — команда `make check` проверяет границу зависимости от Analytics.
- **Чистое отключение:** удаление модуля адаптера из `flint.New(...)` убирает
  его маршруты и пункты меню, не разрушая сохранённые таблицы и данные.
- **Проверка готовности:** после подключения адаптеров выполните миграции и
  диагностику `go run . flint:doctor --strict --json`, чтобы проверить схемы
  БД, подключения и учётные данные провайдеров.

Подробные инструкции по каждому адаптеру см. в [Integrations (EN)](../integrations.md)
и файлах `README.md` внутри каталогов `integrations/*`. Если в примерах
из README указана более ранняя версия, используйте версию с этой страницы.
