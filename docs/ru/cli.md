# Команды Artisan CLI

До подключения `flint.New` в `main.go` стартовый каркас и клиентский каталог
можно создать автономной командой:

```sh
go run github.com/gratiflow/flint-go/cmd/flint install --client=react --auth=host --preset=base
go run github.com/gratiflow/flint-go/cmd/flint prepare-ui --client=react
```

После регистрации панели через `panel.Run(...)` или `laravel.Options.Packages`
все команды `flint:*` доступны через `go run . list` и `go run . <команда> --help`.
Недоступные в текущей конфигурации команды (например, управление аккаунтами при
отключённом `IndependentAuth`) сообщают о недостающей конфигурации и не
изменяют данные.

## Установка, диагностика и обновление

| Команда | Назначение |
| --- | --- |
| `flint:install` | Генерирует `internal/panel/panel.go` (`--client=react\|vue`, `--auth=host\|independent`, `--preset=minimal\|base\|full`, `--base-path`, `--ui`). |
| `flint:doctor` | Проверяет конфиг, причины отключения функций, ожидаемые callback-адреса SSO, HTTPS/`APP_URL`, listener SQL Inspector, `Module.DoctorChecks` (включая `files_slug_idx` GoUploads), миграции, схемы БД и манифест клиента (`--strict`, `--json`, `--index-prefix`). |
| `flint:upgrade` | Проверяет актуальность SDK/контракта и мигрирует устаревшие `file:flint-sdk.tgz` на npm (`--apply`, `--json`). |
| `flint:prepare-ui` | Подготавливает или обновляет клиентский каталог `flint-ui/<client>` по текущим шаблонам. |

## Проверка обновления

Возьмите `SDK_SHA256` из доверенного отчёта сборки SDK. Выберите нужные
приложению проверки. Имена в примере взяты из [теста запросов](https://github.com/gratiflow/flint-go/blob/main/panel_fetch_test.go).

```sh
go run . flint:doctor --strict --json \
  --expect-go=v1.0.0-rc.6 --expect-sdk=1.0.0-rc.6 \
  --expect-fingerprint="$SDK_SHA256" --require-capability=slugEditor \
  --require-route=GET:probe --require-fetch=site:PATCH:site.update \
  --require-fetch=host:POST:host.archive
```

Команда проверяет каждое условие, в том числе повторяющиеся флаги.
Если нужная версия неизвестна, отпечаток отсутствует или значение отличается,
явная проверка вернёт код 1. При локальном `replace` версия Go-модуля может
отсутствовать. Запускайте `--fields` отдельно.

- Сверьте `info.contract` (9), обязательные `requiredCapabilities` и доступные
  `capabilities`. Поле `assetStatus` различает проверенные по манифесту файлы
  (`verified`, количество в `verifiedAssets`), старый манифест без хешей
  (`legacy`), локальный HMR (`development`) и недоступный клиент (`unavailable`).
  Отпечаток SDK относится к исходному коду. Файлы сборки проверяются отдельно.
- `client.translations` предупреждает о пропусках в общих словарях приложения
  с учётом базового языка. Если словарей нет, проверять нечего. Клиентские
  каталоги и переводы Laravel проверяйте отдельно.
- `registry.routes` считает явно именованные маршруты панели и объявления
  fetch для сайта и приложения с поддерживаемым методом. Проверьте параметры
  пути, пересечения адресов, сессии, CSRF, политику и видимость записей
  реальными запросами. Одна роль должна получить доступ, а другая — отказ
  без изменения данных.

## Генераторы кода (`flint:make:*`)

| Команда | Назначение |
| --- | --- |
| `flint:make:module` | Создаёт каркас `flint.Module` (`--auth=host\|rbac\|panel`, `--kind=resources`). |
| `flint:make:resource` | Генерирует `flint.Model` по существующей Go-модели (`--suggest`, `--fields`, `--revision-column`). |
| `flint:make:grid` | Создаёт автономный экран `GetGrid` + `RenderGrid` без CRUD (`--auth`, `--route`). |
| `flint:make:form` | Создаёт автономную форму `GetForm` + `RenderForm` + JSON POST-обработчик (`--auth`, `--route`). |
| `flint:make:action` | Создаёт типизированное действие записи `Action[T]` или `FormAction[T, In]` (`--form`, `--danger`). |
| `flint:make:relation-manager` | Создаёт менеджер связанной таблицы для `flint.Resource[T].RelationManagers` (`--relation`, `--target`, `--allow-create`, `--allow-edit`). |
| `flint:make:page` | Создаёт кастомную Inertia-страницу (Go + React/Vue компонент, `--auth`, `--client=react\|vue\|both`). |
| `flint:make:field` | Создаёт кастомное поле ресурса (Go + React/Vue компонент с автообнаружением в `fields/`). |
| `flint:make:cell` | Создаёт кастомный компонент ячейки (`cells/<kebab>.{tsx,vue}` + Go-хелпер с `DisplayComponent` или `--index-only`). |
| `flint:make:widget` | Создаёт кастомный виджет дашборда (Go + React/Vue компонент с автообнаружением в `widgets/`). |

## Управление администраторами, правами и адаптерами

| Команда | Назначение |
| --- | --- |
| `flint:admin:create EMAIL` | Интерактивно создаёт независимого администратора (первый аккаунт становится владельцем). |
| `flint:admin:list` | Показывает список независимых администраторов, статус, наличие MFA и дату удаления (`--trashed`, `--json`). |
| `flint:admin:password EMAIL` | Меняет пароль администратора и отзывает все его активные сессии. |
| `flint:admin:mfa:reset EMAIL` | Сбрасывает MFA-факторы и отзывает сессии администратора (`--force` без подтверждения). |
| `flint:admin:owner EMAIL` | Назначает существующего независимого администратора владельцем панели. |
| `flint:admin:access:bootstrap NAMESPACE SUBJECT` | Выдаёт права управления ролями первому сотруднику в режиме хост-логина. |
| `flint:invitations:recover` | Восстанавливает незавершённые приглашения администраторов (`--isolated` при распределённых блокировках). |
| `flint:mcp` | Запускает локальный stdio MCP-сервер записей по выданному токену доступа. |
| `flint:mcp-dev` | Запускает локальный Developer MCP для инспекции метаданных страниц и форм из IDE. |
| `flint:uploads:work` | Запускает внешний воркер обработки загрузок адаптера GoUploads. |

Полный перечень флагов и форматов JSON-вывода см. в [английском справочнике CLI](../cli.md).
