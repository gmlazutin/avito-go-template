# TripGo Trip Service

Сервис с HTTP и gRPC API ведёт поездки и их маршруты в PostgreSQL. Если активная поездка долго
не присылает координаты, фоновый пул запрашивает их у устройства через Push Service.
Код разделён на слои, покрыт тестами и инструментирован через OpenTelemetry.

## Возможности

- HTTP API по OpenAPI-контракту;
- PostgreSQL через `pgxpool`, параметризованные запросы собираются `squirrel`;
- атомарная запись поездки и истории статуса;
- защита от двух активных поездок одного водителя и конкурентное завершение;
- идемпотентное создание по `Idempotency-Key`;
- сохранение координат и получение маршрута;
- опрос устаревших поездок батчами через ограниченную приоритетную очередь;
- RFC 9457 `application/problem+json` со стабильными кодами;
- JSON-логи `slog`, HTTP/DB-трейсы и метрики;
- liveness `/health`, readiness `/ready` и graceful shutdown.

## Быстрый запуск

Требуются Go 1.27.1+, `protoc`, `tripgoctl`, Docker и `golangci-lint` v2.15.0.

```bash
tripgoctl cluster start          # один раз на машине
tripgoctl environment start      # PostgreSQL + observability + Push Service + Redpanda
tripgoctl connect                # адреса и URL Jaeger/Grafana/Prometheus
make migrate
make run
```

`environment start` создаёт `.env`; Makefile подключает его и экспортирует переменные.
Адреса PostgreSQL, OTLP и Push Service приходят из env. В `environment.toml` выбрана
лабораторная 4; `PUSH_GRPC_ADDR` берётся из созданного `tripgoctl` файла `.env`.

```bash
curl -fsS http://localhost:8080/health
curl -fsS http://localhost:8080/ready
```

## HTTP API

| Метод | Путь | Успех | Назначение |
|---|---|---:|---|
| `POST` | `/api/v1/trips` | `201` / `200` | создать поездку или вернуть идемпотентный повтор |
| `GET` | `/api/v1/trips/{tripId}` | `200` | получить поездку |
| `POST` | `/api/v1/trips/{tripId}/finish` | `200` | завершить поездку |
| `POST` | `/api/v1/trips/{tripId}/positions` | `201` | сохранить координату |
| `GET` | `/api/v1/trips/{tripId}/positions` | `200` | получить маршрут |
| `GET` | `/health` | `200` | liveness |
| `GET` | `/ready` | `200` / `503` | readiness PostgreSQL |

Источник истины — [`contracts/openapi/trip-service.openapi.yaml`](contracts/openapi/trip-service.openapi.yaml).
Сгенерированный код вручную не редактируется.

## gRPC API

`tripgo.trip.v1.TripService` предоставляет `CreateTrip`, `GetTrip`, `FinishTrip`,
`AddPosition` и `ListPositions`. gRPC и HTTP вызывают одни usecase.
`ListPositions` возвращает весь маршрут по `trip_id`.

| Ошибка | Код gRPC |
|---|---|
| Валидация | `INVALID_ARGUMENT` |
| Поездка не найдена | `NOT_FOUND` |
| Поездка уже завершена | `FAILED_PRECONDITION` |
| Водитель занят | `ALREADY_EXISTS` |
| Внутренняя ошибка | `INTERNAL` |

Для локальной проверки включены health check и reflection.
`grpcurl -plaintext localhost:9091 list` показывает доступные сервисы.

`make generate` собирает версии Go-плагинов из `go.mod` и вызывает установленный
`protoc` для контрактов в `contracts/proto`. Результат находится в `internal/generated`.

Исходящий Push Service также использует gRPC. Соединение переиспользуется,
а таймаут задаётся `PUSH_REQUEST_TIMEOUT`. В логах и метриках различаются коды
`UNAVAILABLE`, `DEADLINE_EXCEEDED` и `RESOURCE_EXHAUSTED`.

## Архитектура

```text
cmd/trip-service          config, запуск и signal handling
internal/container        composition root
internal/config           разбор и валидация env
internal/domain/trip      инварианты, статусы, Finish, доменные ошибки
internal/usecase/trip     create/get/finish, пакет на действие
internal/http/trip        HTTP handler на действие
internal/http/domainerror единый domain error -> status + Problem
internal/http/middleware  Recover -> Tracing -> Logging -> Metrics
internal/repository/trip  SQL-реализация repository
internal/worker/positions сканер, приоритетная очередь, фиксированный пул
internal/gateway/push     gRPC-клиент Push Service
internal/grpc/trip       gRPC-обработчики поездок и координат
internal/infra/postgres   pool и transaction manager
internal/infra/telemetry  slog, OTel providers и instruments
internal/api/httpv1/gen   OpenAPI-код
migrations                goose-миграции
```

Зависимости направлены внутрь:

```text
HTTP transport ──► usecase ──► domain
repository     ──────────────► domain
container      ──► конкретные реализации
```

Интерфейс объявляет потребитель в своём `contract.go`. Usecase знает только узкие
repository/transaction/clock/logging/metrics-интерфейсы, а handler — только о своём
usecase. Моки `mockgen` лежат рядо с потребителем. Границы дополнительно проверяет
`depguard`.

### Домен и ошибки

`domain/trip.Trip` не позволяет менять состояние снаружи. Переход в `completed`
выполняется только `Finish`. Домен не импортирует HTTP, PostgreSQL, OpenAPI или OTel.

Usecase возвращает доменную ошибку, обёрнутую `%w`. `internal/http/domainerror`
в одном месте выбирает HTTP status и `Problem`. Неизвестная ошибка даёт безопасный
`500 internal_error`; внутренний текст попадает только в лог.

### Транзакции и конкурентность

- transaction manager хранит `pgx.Tx` в context и поддерживает вложенный `Do`;
- rollback идёт с `context.WithoutCancel` и ограничен `DATABASE_QUERY_TIMEOUT`;
- partial unique index атомарно защищает от двух активных поездок;
- finish берёт строку `FOR UPDATE`, меняет домен и пишет историю в одной транзакции;
- `Idempotency-Key`, поездка и история также записываются атомарно.
- координата и `last_position_at` сохраняются в одной транзакции под `FOR UPDATE`;
- SQL `GREATEST` не позволяет старой точке уменьшить `last_position_at`;
- отмена ожидающего push и метрика сохранения выполняются после успешного commit.

## Опрос устаревших поездок

```text
ticker → сканер → приоритетная очередь → фиксированный пул → Push Service
                        ↑
             отмена после commit координаты
```

Сканер запускается по тикеру, обходы не накладываются. SQL выбирает только активные
поездки без свежих координат: отсчёт идёт от `last_position_at`, а до первой точки —
от `started_at`. Чтение идёт батчами в одном repeatable-read snapshot. Продолжение
по `(COALESCE(last_position_at, started_at), id)` не использует `OFFSET`.

Очередь на `container/heap` первой отдаёт самую давно молчащую поездку; UUID задаёт
порядок при одинаковом времени. При заполнении более старая задача вытесняет самую
свежую, иначе новая задача дропается. Первый дроп, включая вытеснение, останавливает
обход на этом тике. Постановка не ждёт свободного места. Дроп учитывается в метрике
и логе `Warn`; поездка остаётся в БД и снова участвует в следующей проверке.

Дедупликация действует для ожидающих и уже обрабатываемых задач. Приход координаты
удаляет ожидающую задачу; уже отправленный gRPC-вызов продолжает выполняться. Перед push
воркер перечитывает поездку и пропускает завершённую или уже свежую: это также
закрывает случай, когда сканер прочитал старый snapshot до сохранения координаты.

Для запроса используется `kind=REQUEST_POSITION`, получатель — водитель, в `data`
передаётся `trip_id`. Каждая задача ограничена `PUSH_REQUEST_TIMEOUT`, клиент имеет
таймаут на каждый gRPC-вызов. На задачу приходится одна попытка. Ошибка не останавливает
воркер; повторная постановка возможна на следующем тике. Время отправки в БД и памяти
не хранится, частоту проверок задаёт `POSITION_CHECK_INTERVAL`.

| Переменная | Default | Назначение |
|---|---|---|
| `POSITION_CHECK_INTERVAL` | `30s` | период сканирования |
| `POSITION_STALE_AFTER` | `60s` | порог устаревания координаты |
| `POSITION_WORKERS` | `4` | число воркеров |
| `POSITION_QUEUE_SIZE` | `100` | максимальное число ожидающих задач |
| `POSITION_SCAN_BATCH_SIZE` | `100` | размер порции SQL-выборки |
| `PUSH_GRPC_ADDR` | обязателен | адрес из `.env`, созданного `tripgoctl` |
| `PUSH_REQUEST_TIMEOUT` | `1s` | таймаут задачи и gRPC-вызова |

При остановке HTTP и gRPC перестают принимать запросы и дожидаются текущих, затем
останавливается сканер, очередь закрывается для постановки и воркеры дорабатывают её.
После этого закрываются push-клиент и пул БД. Все шаги используют общий бюджет
`SHUTDOWN_TIMEOUT`. При исчерпании бюджета ожидающие задачи удаляются, контексты
исходящих вызовов отменяются, горутины завершаются; событие записывается в лог.
После рестарта сканер снова читает БД, отдельное восстановление очереди не требуется.

## Observability

Сервис отправляет сигналы по OTLP в OpenTelemetry Collector и не зависит от Jaeger,
Prometheus или Grafana напрямую.

### Логи

- JSON `slog` в stdout, уровень из `LOG_LEVEL`;
- всегда есть `service`, `trace_id`, `span_id`;
- одна запись `request handled`: `Info` для 2xx/4xx, `Error` для 5xx;
- бизнес-события `trip created` и `trip completed`;
- request/response body не логируются.

### Трейсы и метрики

- HTTP span `{method} {http.route}` и PostgreSQL spans через `otelpgx`;
- gRPC spans через `otelgrpc` и гистограммы `rpc.server.duration`, `rpc.client.duration`;
- `db.operation.name`, `db.collection.name`, `error.type`;
- `http.server.request.duration`, `http.server.active_requests`;
- `db.client.operation.duration`;
- `tripgo.trips.created`, `tripgo.trips.completed`, `tripgo.trips.active`.
- `tripgo.positions.saved`;
- `tripgo.stale_checks{result=queued|duplicate|dropped}`;
- `tripgo.stale_checks.rows_read`;
- `tripgo.position_requests.queue.size`, `tripgo.position_requests.workers.active`;
- `tripgo.position_requests{result=success|error|cancelled}`;
- `tripgo.position_requests.duration{result=success|error}` в секундах.

Каждая проверка создаёт `positions.scan`. Задача создаёт самостоятельный корневой
span `positions.request` со span link на проверку; исходящий gRPC span Push Service
вложен в него. Контекст передаётся через W3C TraceContext. Очередь и число занятых
воркеров читаются gauges непосредственно из синхронизированного состояния компонента.

`http.route` всегда содержит шаблон, а не UUID. Middleware выполняются так:

```text
Recover -> Tracing -> Logging -> Metrics -> Router
```

Недоступный collector не останавливает HTTP API: exporters работают асинхронно.

## Конфигурация

Полный безопасный пример — [`.env.example`](.env.example). Ключевые переменные:

| Переменная | Default | Назначение |
|---|---|---|
| `HTTP_ADDR` | `:8080` | адрес HTTP-сервера |
| `GRPC_ADDR` | `:9091` | адрес gRPC-сервера |
| `LOG_LEVEL` | `info` | `debug`, `info`, `warn`, `error` |
| `SHUTDOWN_TIMEOUT` | `10s` | graceful shutdown budget |
| `DATABASE_URL` | обязателен | PostgreSQL DSN |
| `DATABASE_*` | см. `.env.example` | pool и query timeouts |
| `OTEL_SERVICE_NAME` | `trip-service` | `service.name` |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | `http://localhost:4318` | collector endpoint |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | `http/protobuf` | `http/protobuf` или `grpc` |
| `OTEL_RESOURCE_ATTRIBUTES` | namespace/environment | resource attributes |
| `OTEL_TRACES_SAMPLER` | `parentbased_always_on` | trace sampler |

## Команды и тесты

| Команда | Назначение |
|---|---|
| `make generate` | OpenAPI, protobuf и gomock-кодогенерация |
| `make migrate` | накатить миграции |
| `make migrate-down` | откатить до `0` |
| `make run` | запустить сервис |
| `make test` | `-race -count=2`, coverage |
| `make test-integration` | repository-тесты с PostgreSQL |
| `make lint` | линтеры и форматтеры |
| `make build` | собрать `dist/trip-service` |

```bash
tripgoctl environment start
make migrate
make test-integration
```

Integration-тесты имеют build tag `integration`, используют уникальные UUID и удаляют свои
данные. Отдельный сценарий нарушает constraint второй таблицы и проверяет полный
rollback.

Unit-тесты фонового компонента используют управляемый тикер и gomock, без
`time.Sleep`. Проверяются батчи, дропы и вытеснение, дедупликация, отмена, размер пула,
ошибки push, span links и shutdown; `goleak` проверяет утечки горутин.

## Ручная проверка observability

1. Запустить окружение, миграции и сервис.
2. Вызвать `POST /api/v1/trips`.
3. Взять `trace_id` из JSON-лога `request handled`.
4. Найти по нему трейс в Jaeger и проверить вложенный PostgreSQL span.
5. Найти в Grafana/Prometheus `http_server_request_duration`, `tripgo_trips_created`
   и `tripgo_trips_active`.
6. Остановить collector и убедиться, что API продолжает отвечать.

В PR нужно приложить скриншоты трейса и метрик.

## Docker

```bash
docker build -f deploy/Dockerfile -t trip-service:local .
```

В контейнере `DATABASE_URL` и `OTEL_EXPORTER_OTLP_ENDPOINT` должны ссылаться на
`host.docker.internal`, а не на `localhost` контейнера.
