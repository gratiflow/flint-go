# Установка и быстрый старт

Установите Flint `v1.0.0-rc.3` с Laravel Go `v0.7.0`. Для существующего приложения
используйте [руководство по обновлению](upgrading.md).

| Компонент | Проверенная версия |
| --- | --- |
| Go | `1.27.5` |
| Laravel Go (`go.laravel.com`) | `v0.7.0` |
| Node.js (для кастомного клиента) | `24` |
| Vite (для кастомного клиента) | `8` (`^8.0.0`) |

| Задача | Что потребуется |
| --- | --- |
| [Новый проект за 5 минут (SQLite)](#новый-проект-без-логина-на-сайте) | Git и Go (без Node.js и без внешнего PostgreSQL) |
| [Встроить в существующий сайт](#существующий-сайт-с-политикой-сотрудников) | Текущая сессия Laravel, страница входа и политика допуска |
| [Посмотреть панель локально](#локальный-предпросмотр-из-репозитория) | Git, Go, Node.js 24 и Make |

React используется по умолчанию; переключение на Vue не меняет Go-код ресурсов
и страниц. Предсобранные клиенты React 19 и Vue 3.5 поставляются отдельным
Go-модулем `github.com/gratiflow/flint-go-assets` без внешних зависимостей, поэтому
для Go-only проектов сборка фронтенда не требуется.

## Локальный предпросмотр из репозитория

Чтобы быстро оценить интерфейс без интеграции в свой проект:

```sh
git clone https://github.com/gratiflow/flint-go.git
cd flint-go
make deps ui-build
make minimal-vue
```

Для проверки опубликованного тега можно передать `--branch v1.0.0-rc.3` в
`git clone`. Для React выполните `make minimal-react`. В консоли появятся
локальный адрес и
временный пароль. Полный демо-проект с ролями, каталогом, очередями и загрузками
описан в [examples/starter](../../examples/starter/README.md#run-the-example).

### Как проверить изменения в исходниках

В корне репозитория Flint запускайте `make check-fast` во время разработки.
Перед отправкой изменений выполните `make check`. Он проверяет SQLite и
оба клиента, React и Vue, в Chromium. Для пул-реквестов в `main` CI запускает
только `make test-ci` — небольшой набор модульных тестов Go без внешних
зависимостей. Перед выпуском сопровождающий запускает `make verify-release`
локально для полной проверки баз данных, браузерных сценариев и установки.
Подробнее см. [проверки Starter](../../examples/starter/README.md#check-a-starter-change)
и [правила CI](../../CONTRIBUTING.md#what-ci-checks).

## Новый проект без логина на сайте

За пять минут вы запустите панель с независимым входом на локальной базе SQLite.
Начните с [шаблона Laravel Go v0.7.0](https://github.com/laravel/go/tree/v0.7.0).

```sh
git clone --branch v0.7.0 --depth 1 https://github.com/laravel/go.git shop
cd shop
cp .env.example .env
```

Пропишите SQLite и драйвер сессий в `.env`:

```dotenv
APP_URL=http://127.0.0.1:8000
DATABASE_URL=sqlite:./database/shop.sqlite
SESSION_DRIVER=database
```

Зарегистрируйте `sqlite.Driver` в `bootstrap/app.go` (шаблон `laravel/go` по
умолчанию подключает только PostgreSQL):

```go
package bootstrap

import (
    "go.laravel.com/db"
    "go.laravel.com/db/postgres"
    "go.laravel.com/db/sqlite"
)
// В Options(): Drivers: []db.Driver{sqlite.Driver, postgres.Driver},
```

После подключения драйвера SQLite выполните `go mod tidy`, чтобы загрузить
его зависимости. Затем один раз сгенерируйте ключ приложения.

```sh
go mod tidy
go run . key:generate
```

Установите Flint и готовые клиенты React и Vue одной версии.

```sh
go get github.com/gratiflow/flint-go@v1.0.0-rc.3
go get github.com/gratiflow/flint-go-assets@v1.0.0-rc.3
go list -m github.com/gratiflow/flint-go go.laravel.com
```

Команда `go list` должна показать `github.com/gratiflow/flint-go v1.0.0-rc.3`
и `go.laravel.com v0.7.0`. Установите только нужные [адаптеры](integrations.md)
версии `v0.1.0-rc.3`.

### Регистрация панели с независимым входом

Создать стартовый файл `internal/panel/panel.go` можно ещё до подключения Flint
в `main.go` с помощью автономного CLI:

```sh
go run github.com/gratiflow/flint-go/cmd/flint install --client=react --auth=independent
```

Или подключите предсобранный клиент `flintreact.FS()` (или `flintvue.FS()`)
напрямую в `main.go`:

<!-- source: testdata/first-login/main.go | package main -->
```go
package main

import (
    "log"
    "os"

    "app/bootstrap"

    "github.com/gratiflow/flint-go"
    "github.com/gratiflow/flint-go/adminauth"
    flintreact "github.com/gratiflow/flint-go-assets/react"
    flintvue "github.com/gratiflow/flint-go-assets/vue"
)

func main() {
    client := flint.Client(os.Getenv("FLINT_CLIENT"))
    assets := flintreact.FS()
    if client == flint.Vue {
        assets = flintvue.FS()
    }
    panel := flint.New(flint.Config{
        Client:   client,
        ClientFS: assets,
        BasePath: os.Getenv("FLINT_BASE_PATH"),
    }, adminauth.Module(), flint.Dashboard())
    if err := panel.Run(bootstrap.Options()); err != nil {
        log.Fatal(err)
    }
}
```

Выполните миграции, создайте первого владельца и запустите сервер:

```sh
mkdir -p database
go mod tidy
go run . migrate
go run . flint:admin:create owner@example.test
SERVER_HOST=127.0.0.1 go run . serve
```

Откройте `http://127.0.0.1:8000/admin` и войдите на `/admin/login`. Первый
созданный администратор автоматически получает права владельца
([подробнее о независимом входе](admin-auth.md)).

Пример выше поддерживает оба клиента. Чтобы переключиться на Vue и изменить
префикс, остановите сервер и запустите его с новыми параметрами.

```sh
FLINT_CLIENT=vue FLINT_BASE_PATH=/office SERVER_HOST=127.0.0.1 go run . serve
```

Форма входа автоматически переместится на `/office/login`.

## Существующий сайт с политикой сотрудников

Если у сайта уже есть собственная форма входа и сессия Laravel Go, не
подключайте `adminauth.Module()`. Передайте в `flint.Config` маршрут входа
сайта (`LoginURL`) и политику допуска (`Authorize`):

```go
panel := flint.New(flint.Config{
    Client:    flint.React,
    ClientFS:  flintreact.FS(),
    BasePath:  "/admin",
    LoginURL:  "/staff/sign-in",
    Authorize: authorizeStaff,
}, flint.Shell()...)
if err := panel.Run(bootstrap.Options()); err != nil {
    log.Fatal(err)
}
```

`flint.Shell()` добавляет дашборд, боковое меню, хлебные крошки и глобальный
поиск без создания новых таблиц в БД. Подробнее — в разделе
[Существующий сайт на Laravel Go](host-application.md).

## Кастомный фронтенд и Vite HMR

Когда проекту нужны собственные React/Vue страницы, поля или виджеты, создайте
клиентский каталог одной командой:

```sh
go run github.com/gratiflow/flint-go/cmd/flint install --client=react --ui
cd flint-ui/react
npm install
npm run dev
```

Для Vue передайте `--client=vue` (после подключения Flint та же команда доступна
через `go run . flint:install --client=vue --ui`). Проверьте версию SDK
в `package.json` — `@gratiflow/flint-react@1.0.0-rc.3` или `@gratiflow/flint-vue@1.0.0-rc.3`.

В режиме `APP_ENV=local` укажите в `flint.Config` поле
`Vite: vite.New("flint-ui/react")` для React или `Vite: vite.New("flint-ui/vue")`
для Vue. Flint подхватит активный Vite dev-сервер с HMR без предварительной
сборки `dist/`. Перед деплоем проверьте типы и соберите клиент в его каталоге.

```sh
npm run typecheck:extensions
npm run build
```

Вернитесь в корень приложения. Передайте собранный `dist/` в `Config.ClientFS`
(через `os.DirFS` или `embed.FS`) и проверьте готовность к запуску.

```sh
go run . migrate
go run . flint:doctor --strict --json
```

## Диагностика частых проблем

| Симптом | Причина | Решение |
| --- | --- | --- |
| `no client assets configured` при старте | Не передан `Config.ClientFS` вне исходников Flint | Подключите `flintreact.FS()` / `flintvue.FS()` или `os.DirFS("flint-ui/react/dist")`. |
| Редирект на несуществующий `/login` | Не указан `Config.LoginURL` | Задайте маршрут входа вашего сайта в `LoginURL`. |
| Авторизованный пользователь видит 403 | Политика `Authorize` отклонила `flint.Principal` | Проверьте `Namespace`, `Subject` и проверку роли сотрудника в политике хоста. |
| `flint:admin:create is unavailable` | Включён режим логина хоста | Войдите через сайт или подключите `adminauth.Module()` и прогоните миграции. |
| Ошибка старта с кастомным клиентом | В `flint-manifest.json` нет нужной страницы или редактора | [Установите SDK для вашей версии Flint](upgrading.md) и пересоберите `dist/`. |
