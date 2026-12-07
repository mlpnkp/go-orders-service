# Сервис заказов

Backend-сервис заказов на Go, итоговый проект курса. Сервис создает заказы, отдает один заказ и список, меняет статус по правилам и хранит историю статусов. Данные лежат в PostgreSQL, схема создается миграциями при старте.

Стек: Go 1.22+, роутер `chi`, PostgreSQL 16 через `pgx/v5`, миграции `goose`, логи `log/slog`, Swagger через `swaggo`, тесты на `testing` и `testify`, Docker Compose.

## Быстрый старт

Нужны Go 1.22+ и Docker.

```bash
cp .env.example .env
make db-up
make run
```

`make db-up` поднимает PostgreSQL в Docker и ждет healthcheck. `make run` загружает `.env` и запускает сервис, сервис сам применяет миграции. В логе появятся строки `connected to database`, `migrations applied` и `starting HTTP server`.

Проверка:

```bash
curl http://localhost:8080/health
```

Swagger UI: http://localhost:8080/swagger/index.html.

Остановка: Ctrl+C. Сервис перестает принимать запросы, ждет текущие до `SHUTDOWN_TIMEOUT`, закрывает пул соединений с БД и пишет это в лог.

### Все в Docker

```bash
make up
```

Команда собирает образ из `Dockerfile` и поднимает PostgreSQL и сервис через Docker Compose. Сервис стартует только после того, как база прошла healthcheck. Остановить: `docker compose --profile app down`, с удалением данных: `docker compose --profile app down -v`.

## Настройки

Все переменные окружения перечислены в `.env.example`. Сервис сам `.env` не читает, его загружает `make run`.

| Переменная | По умолчанию | Что задает |
|---|---|---|
| `HTTP_ADDR` | `:8080` | адрес HTTP-сервера |
| `DATABASE_URL` | нет, обязательна | строка подключения к PostgreSQL |
| `DB_MAX_CONNS` | `10` | размер пула соединений |
| `DB_QUERY_TIMEOUT` | `3s` | таймаут одной операции с БД |
| `SHUTDOWN_TIMEOUT` | `10s` | сколько ждать активные запросы при остановке |
| `TEST_DATABASE_URL` | нет | база для интеграционных тестов |
| `POSTGRES_USER`, `POSTGRES_PASSWORD`, `POSTGRES_DB` | `orders` | учетные данные PostgreSQL в Docker Compose |

Файл `.env` в git не попадает, он есть в `.gitignore`. Пароль в `.env.example` подходит только для локальной базы из Docker Compose.

## Проверки

```bash
go test ./...
go test -race ./...
go vet ./...
go build ./...
make test-integration
```

`go test ./...` запускает модульные и API-тесты. Интеграционные тесты без `TEST_DATABASE_URL` пропускаются. `make test-integration` запускает их на базе `orders_test`, которую Docker Compose создает при первом старте контейнера (`deploy/initdb`). Рабочая база `orders` тестами не трогается.

| Команда | Что делает |
|---|---|
| `make db-up`, `make db-down` | поднять и остановить PostgreSQL |
| `make run` | запустить сервис с настройками из `.env` |
| `make up` | собрать образ и запустить сервис с базой в Docker |
| `make test` | все тесты с `-race` |
| `make test-integration` | интеграционные тесты на PostgreSQL |
| `make cover` | покрытие пакетов `internal/...` |
| `make migrate-down` | откатить последнюю миграцию через goose CLI |
| `make swagger` | перегенерировать `docs/` |
| `make check` | gofmt, `comment-guard`, `go vet`, тесты, сборка |

## Структура

```text
cmd/api/main.go                     конфиг, подключение к БД, миграции, HTTP-сервер, graceful shutdown
internal/config/                    чтение и проверка переменных окружения
internal/order/                     модель заказа, статусы и переходы, ошибки, интерфейс Repository
internal/service/                   бизнес-логика: валидация, итоговая стоимость, переходы, история
internal/repository/postgres/       подключение, миграции, SQL-репозиторий с транзакциями
internal/handler/                   маршруты, обработчики, ошибки в HTTP-коды, middleware
migrations/                         SQL-миграции goose, встроены в бинарник через embed
tests/integration/                  интеграционные тесты на PostgreSQL
docs/                               сгенерированный Swagger
deploy/initdb/                      создание тестовой базы в контейнере PostgreSQL
```

Запрос проходит путь `handler → service → repository → PostgreSQL`, контекст HTTP-запроса передается первым аргументом через все слои до SQL. Сервис зависит только от интерфейса `order.Repository`, реализацию и часы `main` передает через `service.NewOrderService(repository, time.Now)`.

## Схема БД

```text
orders                    order_items                     order_status_history
id          BIGSERIAL PK  order_id  BIGINT FK -> orders   id          BIGSERIAL PK
status      TEXT          position  INTEGER               order_id    BIGINT FK -> orders
total_price BIGINT        name      TEXT                  status      TEXT
created_at  TIMESTAMPTZ   quantity  BIGINT                changed_at  TIMESTAMPTZ
                          price     BIGINT
                          PK (order_id, position)
```

Ограничения в самой БД: статус только из четырех значений, `total_price`, `quantity` и `price` больше нуля, название позиции не пустое. Внешние ключи удаляются каскадом вместе с заказом. Позиции читаются по первичному ключу `(order_id, position)` в порядке добавления, для истории есть индекс `(order_id, id)`.

Миграция одна, `migrations/00001_create_orders.sql`, в ней есть секции `Up` и `Down`. Сервис применяет новые миграции при каждом старте, уже примененные goose пропускает по таблице `goose_db_version`, поэтому повторный запуск схему не ломает.

## Транзакции и конкурентность

Создание заказа одной транзакцией пишет строку в `orders`, позиции в `order_items` и первую запись истории. Если любая вставка падает, транзакция откатывается целиком.

Смена статуса тоже идет в транзакции: `SELECT ... FOR UPDATE` блокирует строку заказа, сервис проверяет переход, затем обновляется статус и добавляется запись истории. Экземпляров сервиса может быть несколько, запросов к одному заказу тоже: второй запрос ждет блокировку и видит уже новый статус. Правило перехода остается в сервисе, репозиторий принимает его функцией `Update(ctx, id, apply)`.

## Контекст и таймауты

Каждая операция репозитория оборачивает контекст запроса в `context.WithTimeout(ctx, DB_QUERY_TIMEOUT)`. Если клиент отменил запрос или база не ответила вовремя, запрос к PostgreSQL прерывается и клиент получает 500. Подключение и миграции при старте ограничены 10 секундами. У HTTP-сервера заданы таймауты чтения, записи и простоя.

## API

Запросы и ответы в JSON. Цена хранится целым числом в минимальных единицах, например в копейках.

| Метод | Путь | Назначение | Успех |
|---|---|---|---:|
| GET | `/health` | проверка доступности | 200 |
| POST | `/api/v1/orders` | создание заказа | 201 |
| GET | `/api/v1/orders` | список заказов по возрастанию ID | 200 |
| GET | `/api/v1/orders/{id}` | один заказ | 200 |
| PATCH | `/api/v1/orders/{id}/status` | смена статуса | 200 |
| GET | `/api/v1/orders/{id}/history` | история статусов по времени | 200 |

Создание заказа:

```bash
curl -X POST http://localhost:8080/api/v1/orders \
  -H 'Content-Type: application/json' \
  -d '{"items":[{"name":"Keyboard","quantity":1,"price":500000},{"name":"Mouse","quantity":3,"price":150000}]}'
```

```json
{
  "id": 1,
  "items": [
    {"name": "Keyboard", "quantity": 1, "price": 500000},
    {"name": "Mouse", "quantity": 3, "price": 150000}
  ],
  "total_price": 950000,
  "status": "new",
  "created_at": "2026-12-07T10:51:09.854879Z"
}
```

Смена статуса и история:

```bash
curl -X PATCH http://localhost:8080/api/v1/orders/1/status \
  -H 'Content-Type: application/json' \
  -d '{"status":"processing"}'
curl http://localhost:8080/api/v1/orders/1/history
```

```json
[
  {"status": "new", "changed_at": "2026-12-07T10:51:09.854879Z"},
  {"status": "processing", "changed_at": "2026-12-07T10:51:09.916193Z"}
]
```

## Правила

При создании проверяется, что позиций от 1 до 100, у каждой непустое название (строка из пробелов считается пустой), `quantity > 0` и `price > 0`. `total_price` равен сумме `price × quantity`. Если сумма не помещается в `int64`, заказ отклоняется с ошибкой валидации.

Новый заказ получает статус `new`, первая запись истории создается вместе с ним. Разрешены переходы `new → processing`, `new → cancelled`, `processing → completed`, `processing → cancelled`. Из `completed` и `cancelled` перейти нельзя, переход в тот же статус тоже запрещен. Отклоненный переход не меняет заказ и не пишет историю.

## Ошибки

Формат всех ошибок:

```json
{"error": "status transition is not allowed", "code": "INVALID_STATUS_TRANSITION"}
```

| Код ответа | `code` | Когда |
|---:|---|---|
| 400 | `INVALID_JSON` | тело не JSON, лишние поля, неверные типы, больше одного объекта |
| 400 | `VALIDATION_ERROR` | заказ не прошел валидацию, в `error` поле и причина, например `items[0].price must be greater than 0` |
| 400 | `INVALID_ID` | `id` в пути не положительное целое в десятичной записи без знака и ведущих нулей |
| 400 | `INVALID_STATUS` | статуса нет среди `new`, `processing`, `completed`, `cancelled` |
| 404 | `ORDER_NOT_FOUND` | заказа с таким `id` нет |
| 404 | `NOT_FOUND` | неизвестный путь |
| 405 | `METHOD_NOT_ALLOWED` | метод не поддерживается для этого пути, допустимые методы в заголовке `Allow` |
| 409 | `INVALID_STATUS_TRANSITION` | переход статуса запрещен |
| 413 | `BODY_TOO_LARGE` | тело запроса больше 1 МиБ |
| 415 | `UNSUPPORTED_MEDIA_TYPE` | у POST или PATCH нет заголовка `Content-Type: application/json` |
| 500 | `INTERNAL_ERROR` | ошибка БД, таймаут или паника, детали пишутся только в лог |

Предметные ошибки объявлены в `internal/order/errors.go`. Репозиторий переводит `pgx.ErrNoRows` в `order.ErrOrderNotFound`, сервис оборачивает ошибки через `%w`, а `handler.writeServiceError` выбирает код через `errors.Is` и `errors.As` в одном месте.

## Логи и middleware

Логи пишутся в stdout в JSON через `log/slog`. На каждый запрос пишется одна строка с `method`, `path`, `status`, `aborted`, `duration` и `request_id`:

```json
{"time":"2026-12-07T13:51:09.854+03:00","level":"INFO","msg":"http request","method":"POST","path":"/api/v1/orders","status":201,"aborted":false,"duration":"6.1ms","request_id":"ac2c5e21fbf4a469"}
```

`request_id` сервис генерирует сам на каждый запрос и отдает клиенту в заголовке `X-Request-ID`. Recovery middleware перехватывает панику, пишет в лог значение и стек и отвечает `500 INTERNAL_ERROR`, сервер продолжает работать. Если ответ уже начал уходить, соединение обрывается через `http.ErrAbortHandler`, чтобы клиент не принял обрезанный ответ за успешный.

## Тесты

Модульные тесты:
- `internal/service`: создание, валидация, итоговая стоимость, получение и список, все переходы статусов, запрет менять конечные статусы, история и ее порядок, ошибки репозитория. Репозиторий подменен фейком, часы подменены, покрытие 100%;
- `internal/order`: вся таблица переходов 4×4, неизвестные статусы, `ValidationError`;
- `internal/config`: значения по умолчанию, переопределения и ошибки в переменных окружения.

API-тесты в `internal/handler`: все маршруты, коды ответов, формат ошибок, 404 и 405 с `Allow`, 413, 415, `null` в теле, recovery middleware.

Интеграционные тесты в `tests/integration` на настоящем PostgreSQL:
- сквозной сценарий через HTTP: создание, чтение, список, переходы, 404 и 409, история, проверка строк в таблицах;
- создание заказа атомарно: при ошибке вставки позиции в базе не остается ни заказа, ни истории;
- откат смены статуса, если правило вернуло ошибку;
- две одновременные смены статуса одного заказа: проходит ровно одна. Без `FOR UPDATE` этот тест падает;
- таймаут запроса к БД;
- миграции: повторный запуск ничего не применяет, `down` удаляет таблицы, `up` создает их снова.

## Swagger

Аннотации лежат над `main` в `cmd/api/main.go` и над обработчиками в `internal/handler/orders.go`. Перегенерация:

```bash
go install github.com/swaggo/swag/cmd/swag@latest
make swagger
```
