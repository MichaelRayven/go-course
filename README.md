# TripGo — репозиторий для лабораторных работ

Заготовка курса «Разработка микросервисов на Go». Здесь вы делаете все пять
работ: каждая следующая продолжает предыдущую, переписывать сервис с нуля не
нужно.

## Trip Service

### Запуск

Понадобятся Go, `make` и установленный [`tripgoctl`](https://github.com/course-go-autumn-2026/course-infra).
Локальное окружение поднимает PostgreSQL и коллектор телеметрии (Jaeger,
Prometheus, Grafana) и создаёт `.env` с актуальными адресами:

```bash
tripgoctl cluster start
tripgoctl environment start
tripgoctl connect        # ссылки на Jaeger, Grafana, Prometheus

make migrate
make run
```

`Makefile` подхватывает `.env` сам. `tripgoctl` не пишет в `.env` таймауты
HTTP-сервера (`HTTP_*_TIMEOUT`), их нужно добавить вручную, значения есть в
`.env.example`. Без любой обязательной переменной сервис не стартует и пишет,
какой не хватает.

```bash
make generate          # код по OpenAPI и моки (go generate)
make migrate           # миграции в DATABASE_URL
make run               # запустить trip-service
make lint              # golangci-lint, конфиг в .golangci.yml
make fmt               # gofumpt + gci
make test              # unit-тесты с -race, печатает покрытие domain + usecase
make test-integration  # тесты репозитория на PostgreSQL из tripgoctl
```

### Тесты

- `make test` гоняет все unit-тесты с `-race` и печатает итоговое покрытие
  пакетов `internal/domain/...` и `internal/usecase/...`. Внешние зависимости
  в них только моки `gomock`, сгенерированные `go:generate` в `mocks_test.go`.
- `make test-integration` запускает тесты с билд-тегом `integration` против
  базы из `tripgoctl environment start` (адрес берётся из `DATABASE_URL`).
  Каждый тест создаёт поездки со своими ID и удаляет их после себя, поэтому
  тесты независимы и проходят повторно (`-count=2`). Среди них тест на откат:
  `INSERT` в `trips` проходит, `INSERT` в `trip_status_history` отклоняет
  `CHECK`-ограничение базы, и после `ROLLBACK` нет ни одной из двух строк.

### Переменные окружения

| Переменная | Назначение |
|---|---|
| `HTTP_ADDR` | адрес HTTP-сервера |
| `HTTP_READ_TIMEOUT` | таймаут чтения запроса |
| `HTTP_READ_HEADER_TIMEOUT` | таймаут чтения заголовков |
| `HTTP_WRITE_TIMEOUT` | таймаут записи ответа |
| `HTTP_IDLE_TIMEOUT` | таймаут keep-alive соединения |
| `DATABASE_URL` | строка подключения PostgreSQL |
| `DATABASE_MAX_CONNS` | максимальный размер пула |
| `DATABASE_MIN_CONNS` | минимальный размер пула |
| `DATABASE_MAX_CONN_LIFETIME` | максимальное время жизни соединения |
| `DATABASE_CONNECT_TIMEOUT` | таймаут подключения к PostgreSQL |
| `DATABASE_QUERY_TIMEOUT` | таймаут запросов и транзакций |
| `SHUTDOWN_TIMEOUT` | таймаут graceful shutdown |
| `LOG_LEVEL` | минимальный уровень JSON-логов (`debug`, `info`, `warn`, `error`) |
| `OTEL_SERVICE_NAME` | `service.name` в трейсах и метриках |
| `OTEL_EXPORTER_OTLP_ENDPOINT` | адрес коллектора |
| `OTEL_EXPORTER_OTLP_PROTOCOL` | только `http/protobuf` |
| `OTEL_RESOURCE_ATTRIBUTES` | `service.namespace`, `deployment.environment` |
| `OTEL_TRACES_SAMPLER` | сэмплер трейсов, например `parentbased_always_on` |
| `GRPC_ADDR` | адрес gRPC-сервера (`:9091`) |
| `PUSH_TRANSPORT` | транспорт Push Service: `grpc` (по умолчанию) или `http` |
| `PUSH_GRPC_ADDR` | адрес gRPC Push Service (генерируется `tripgoctl`) |
| `PUSH_REQUEST_TIMEOUT` | таймаут вызова Push Service (`1s`) |
| `BROKER_BROKERS` | список адресов брокера Kafka/Redpanda через запятую |
| `BROKER_PUBLISH_TIMEOUT` | таймаут синхронной публикации в брокер (`1s` по умолчанию; должен быть строго меньше `HTTP_WRITE_TIMEOUT`) |
| `TRIP_EVENTS_TOPIC` | топик исходящих событий (`trip.events.v1`) |
| `TRIP_COMMANDS_TOPIC` | топик входящих команд (`trip.commands.v1`) |
| `TRIP_COMMANDS_DLQ_TOPIC` | топик DLQ (`trip.commands.v1.dlq`) |
| `CONSUMER_GROUP` | имя consumer-группы (`trip-service`) |

### Архитектура

Зависимости направлены внутрь: транспорт и репозиторий знают про usecase,
usecase знает про домен, домен не знает ни про кого.

| Слой | Пакеты | Что делает | Что не импортирует |
|---|---|---|---|
| домен | `domain/trip` | `Trip`, `New` с валидацией, `Finish`, доменные ошибки | ничего кроме stdlib и `uuid` |
| usecase | `usecase/trip/{create,get,finish}` | один сценарий на пакет, границы транзакции, бизнес-логи и счётчики | `net/http`, `chi`, `pgx`, `squirrel`, `generated` |
| транспорт | `http/trip/{create,get,finish}`, `http/health`, `http/domainerror`, `http/middleware`, `http/router` | разбор запроса, ответ, маппинг ошибок, middleware | `repository`, `infra` |
| данные | `repository/trip` | SQL через squirrel, перевод ошибок PostgreSQL в доменные | транспорт |
| инфраструктура | `infra/postgres`, `infra/telemetry` | пул, транзакции, OpenTelemetry, логгер | — |

Правила проверяет `depguard` в `.golangci.yml`, поэтому нарушение слоя
ломает `make lint`.

Все зависимости создаются и связываются в `internal/container`: это
единственное место, где встречаются `pgxpool.New` и конструкторы
репозиториев. `cmd/trip-service/main.go` читает конфигурацию, вызывает
`container.New`, запускает сервер и ждёт сигнала остановки.

**Где объявлены интерфейсы и почему.** Интерфейсы объявляет потребитель, в
`contract.go` своего пакета, и они неэкспортируемые: `usecase/trip/finish`
объявляет `tripRepository` ровно с теми тремя методами, которые вызывает, и
`txManager` с одним `Do`. Реализация (`repository/trip.Repository`) ничего про
эти интерфейсы не знает, в Go они удовлетворяются неявно. Так usecase
формулирует, что ему нужно, интерфейсы остаются узкими, моки генерируются по
одному файлу, а реализацию можно заменить, не трогая usecase. Тем же правилом
хендлеры объявляют интерфейс своего usecase, а usecase объявляет
`tripCounter` вместо зависимости от OpenTelemetry.

**Отступления от раскладки задания.** Общий пакет `internal/model` не
понадобился: вход сценария создания, `create.Input`, нужен только usecase
`create` и его хендлеру, поэтому лежит в самом usecase. Поездку между слоями
передаёт доменный `trip.Trip`. Ответы и ошибки HTTP пишет пакет
`http/respond`, чтобы не дублировать это в каждой ручке.

### Observability

- **Трейсы.** Middleware `Tracing` (`otelhttp`) создаёт корневой спан
  `{method} {http.route}`, например `POST /api/v1/trips`. Каждый запрос в базу
  даёт дочерний спан с `db.operation.name` и `db.collection.name`: трейсер
  повешен на пул pgx (`infra/postgres/tracer.go` поверх `otelpgx`), репозиторий
  про телеметрию не знает. Ответ 5xx и ошибка запроса в базу помечают спан
  `codes.Error` и `error.type`.
- **Метрики.** `http.server.request.duration`,
  `http.server.active_requests`, `db.client.operation.duration`,
  `tripgo.trips.created`, `tripgo.trips.completed`. В `http.route` всегда
  шаблон маршрута: с подставленным `tripId` каждая поездка заводила бы свою
  временную серию.
- **Логи.** `slog`, JSON в stdout. Обработчик в `infra/telemetry/log.go`
  добавляет в запись `trace_id` и `span_id`, если в контексте есть спан, так
  по `trace_id` из лога находится трейс в Jaeger. Логгер передаётся
  зависимостью.
- **Middleware**: `Recover → Tracing → Logging → Metrics → роутер`. `Logging`
  стоит внутри `Tracing`, поэтому его запись `request handled` уже видит спан
  запроса. Уровень `Info` для 2xx и 4xx, `Error` для 5xx, тела не логируются.
- Провайдеры OpenTelemetry передаются зависимостями, глобальные
  `otel.SetTracerProvider` не используются. Если коллектор недоступен,
  экспорт падает в фоне с предупреждением в логе, запросы обслуживаются как
  обычно.

### Решения

Транзакции выполняются с уровнем изоляции `READ COMMITTED`. Для этой работы его
достаточно: конкурентные инварианты обеспечиваются атомарным условным `UPDATE`
и ограничениями PostgreSQL, а более строгая изоляция добавила бы лишние ошибки
сериализации без необходимости.

Менеджер транзакций открывает транзакцию, сохраняет `pgx.Tx` в `context.Context`
и передаёт обогащённый контекст callback-функции. Репозиторий выбирает
исполнителя из контекста: внутри `Do` используется транзакция, в остальных случаях — пул.
Вложенный `Do` обнаруживает существующую транзакцию и переиспользует её.
Успешный callback приводит к `COMMIT`, ошибка или паника — к `ROLLBACK`.
Операции транзакции ограничены `DATABASE_QUERY_TIMEOUT`.

Создание поездки и начальная запись в `trip_status_history` выполняются в одной
транзакции. Запрет двух активных поездок одного водителя закреплён частичным
уникальным индексом по `driver_id WHERE status = 'active'`; нарушение индекса
распознаётся по PostgreSQL-коду `23505` и возвращается как `409 driver_busy`.

Завершение поездки: usecase загружает поездку, доменный `Trip.Finish` проверяет
переход статуса, репозиторий сохраняет результат условным `UPDATE ... WHERE
status = 'active'`. Доменное правило даёт понятную ошибку, а условие в `UPDATE`
защищает от гонки: из двух одновременных запросов второй получает ноль строк и
`409 trip_completed`.

Ошибки домена объявлены в `domain/trip/errors.go`, ошибки валидации несут поле
и причину (`*trip.ValidationError`). Перевод в HTTP собран в одном месте,
`http/domainerror.Problem`. Любая неизвестная ошибка становится `500
internal_error` с общим текстом, сама ошибка пишется в лог один раз. Ошибка
`ErrFinishBeforeStart` тоже даёт 500: время завершения выставляет сервер, и
клиент не может её вызвать.

Структуры передаются между слоями по значению, указатель возвращается там, где
результата может не быть (`*trip.Trip, error`).

## Опрос устаревших поездок (Lab 3)

Сервис принимает координаты активных поездок, хранит маршрут в `trip_positions`
и периодически запрашивает свежую координату у водителя через Push Service,
если данные давно не поступали.

```text
PostgreSQL (trips, trip_positions)
           |
           v
Scanner (time.Ticker) -> FetchStaleTrips()
           |
           v
Queue (dedup map[tripID] + bounded chan Job)
           |
           v
Worker Pool (фиксированное число воркеров)
           |
           v
Push Gateway (HTTP client с таймаутом + W3C traceparent)
           |
           v
Push Service: POST /api/v1/push (REQUEST_POSITION)
```

- **HTTP API координат:**
  - `POST /api/v1/trips/{tripId}/positions` — в одной транзакции сохраняет точку в `trip_positions` и обновляет `trips.last_position_at = GREATEST(...)`, после коммита отменяет задачу в очереди (`Queue.Cancel`) и увеличивает `tripgo.positions.saved`.
  - `GET /api/v1/trips/{tripId}/positions` — возвращает историю координат в порядке `(recorded_at ASC, id ASC)`.
- **Выборка устаревших поездок:** сканер по тикеру ищет активные поездки с `COALESCE(last_position_at, started_at) < threshold`, используя частичный индекс `trips_stale_active_idx`.
- **Поведение при переполнении очереди:** очередь ограничена `POSITION_QUEUE_SIZE`. Если буфер заполнен, новая задача не блокирует сканер, а отбрасывается (`dropped`), пишется предупреждение в лог (`Warn`) и инкрементируется метрика `tripgo.stale_checks{result="dropped"}`. Поездка попадёт в выборку снова на следующем тике, если координата так и не придёт.
- **Отмена задачи:** при получении новой координаты `Cancel(tripID)` удаляет поездку из реестра `inFlight` (задача, ждущая в канале, пропускается воркером; уже выполняющийся HTTP-запрос отменяется через `context.CancelFunc`).
- **Сознательные упрощения:**
  1. Выборка идёт без `LIMIT` (при десятках тысяч поездок в проде нужна keyset-пагинация батчами).
  2. Очередь построена на FIFO-канале, а не на приоритетной куче (`container/heap`).
  3. Время последнего пуша в БД не сохраняется: повторный запрос возможен на следующем тике сканера.
- **Конфигурация:**
  - `POSITION_CHECK_INTERVAL` (`30s`) — интервал сканирования БД;
  - `POSITION_STALE_AFTER` (`60s`) — порог устаревания координаты;
  - `POSITION_WORKERS` (`4`) — число воркеров пула;
  - `POSITION_QUEUE_SIZE` (`100`) — ёмкость буфера очереди;
  - `PUSH_HTTP_URL` — базовый URL Push Service;
  - `PUSH_REQUEST_TIMEOUT` (`1s`) — таймаут одного HTTP-запроса;
  - `SHUTDOWN_TIMEOUT` (`10s`) — общий бюджет корректного завершения (HTTP -> Scanner -> Worker Pool -> Push Client / DB Pool / Telemetry).
- **Телеметрия:** метрики `tripgo.positions.saved`, `tripgo.stale_checks{result}`, `tripgo.position_requests.queue.size`, `tripgo.position_requests.workers.active`, `tripgo.position_requests{result}`, `tripgo.position_requests.duration`; спан воркера связан со спаном сканирования через span link.
- **Проверка:**

```bash
go test -race -count=1 ./...
go test -tags=integration -race ./internal/repository/trip/...
```

Утечки горутин в `internal/worker/positions` проверяются через `goleak.VerifyTestMain`.

## gRPC, события и сквозная трассировка (Lab 4)

### gRPC API (`tripgo.trip.v1.TripService`)

gRPC-сервер поднимается параллельно с HTTP на `GRPC_ADDR` (по умолчанию `:9091`) и вызывает те же экземпляры usecase — бизнес-логика и доступ к БД не дублируются. Включены `grpc_health_v1` и server reflection (для `grpcurl`). При остановке сервиса оба сервера завершаются параллельно в общем graceful shutdown (`http.Server.Shutdown` и `grpc.Server.GracefulStop` с фолбэком на `Stop` по `SHUTDOWN_TIMEOUT`).

**Методы:**
- `CreateTrip(CreateTripRequest) returns (Trip)`
- `GetTrip(GetTripRequest) returns (Trip)`
- `FinishTrip(FinishTripRequest) returns (Trip)`
- `AddPosition(AddPositionRequest) returns (Position)`
- `ListPositions(ListPositionsRequest) returns (ListPositionsResponse)`

**Маппинг доменных ошибок (`internal/grpc/domainerror`):**

| Доменная ошибка | gRPC-код | HTTP (для сравнения) |
|---|---|---|
| `*trip.ValidationError` | `INVALID_ARGUMENT` | `400` |
| `trip.ErrTripNotFound` | `NOT_FOUND` | `404` |
| `trip.ErrTripCompleted` | `FAILED_PRECONDITION` | `409` |
| `trip.ErrDriverBusy` | `ALREADY_EXISTS` | `409` |
| прочее (`ErrFinishBeforeStart`, ошибки БД) | `INTERNAL` | `500` |

**Interceptor'ы и трассировка:** `otelgrpc.NewServerHandler` (W3C TraceContext) → `Logging` → `Metrics` (`rpc.server.duration`) → `Recover`.

**Генерация proto:** `make generate` использует `protoc` (должен быть установлен в системе) и плагины `protoc-gen-go`, `protoc-gen-go-grpc` из `go.mod` (`tool`).

### Перевод Push Service на gRPC

Гейтвей Push Service переведён на gRPC (`internal/gateway/push/grpc_gateway.go`): один переиспользуемый `*grpc.ClientConn` создаётся при старте, каждый вызов ограничен `PUSH_REQUEST_TIMEOUT`, коды `UNAVAILABLE`, `DEADLINE_EXCEEDED`, `RESOURCE_EXHAUSTED` различаются в логах (`Warn`) и метрике `rpc.client.duration`. HTTP-реализация оставлена и выбирается через `PUSH_TRANSPORT=http` (по умолчанию `grpc`). Интерфейс `pushGateway` не менялся — usecase и воркеры не затрагивались.

### Топики Kafka / Redpanda, ключи и заголовки

| Параметр | `trip.events.v1` | `trip.commands.v1` | `trip.commands.v1.dlq` |
|---|---|---|---|
| Роль сервиса | Producer | Consumer (`trip-service`) | Producer (DLQ) |
| Сообщение | `TripCompletedEvent` (JSON) | `CreateTripCommand` (JSON) | исходное тело как есть |
| Ключ | `trip_id` | `driver_id` | исходный ключ |
| Заголовки | `event_type`, `event_id`, `content-type: application/json`, `traceparent` | `content-type: application/json`, `traceparent` (опц.) | исходные + `dlq.reason`, `dlq.error`, `dlq.original_topic`, `dlq.original_partition`, `dlq.original_offset`, `dlq.occurred_at` |

- Ключ `driver_id` в `trip.commands.v1` гарантирует, что команды по одному водителю попадают в одну партицию и обрабатываются последовательно.
- Ключ `trip_id` в `trip.events.v1` сохраняет порядок событий в рамках одной поездки.

### Схема обработки ошибок consumer'а и идемпотентность

```text
Kafka (trip.commands.v1, DisableAutoCommit)
  -> Extract W3C TraceContext -> span "consume"
  -> JSON parse & validate (неизвестные поля игнорируются)
       ├─ ошибка парсинга/валидации -> publish в DLQ -> commit offset
       └─ валидно -> TxManager.Do:
            1. inbox.Exists(command_id) -> если есть: result=duplicate -> commit offset
            2. create.Usecase.Execute(txCtx, input)
            3. inbox.MarkProcessed(command_id, trip_id) (ON CONFLICT DO NOTHING)
            ├─ ok -> result=ok -> commit offset
            ├─ ErrDriverBusy + command_id уже в inbox (гонка дубля) -> result=duplicate -> commit offset
            └─ любая другая ошибка (в т.ч. реальный ErrDriverBusy) -> publish в DLQ -> commit offset
                 (если сам publish в DLQ упал -> оффсет НЕ коммитим)
```

Партиции обрабатываются параллельно, внутри одной партиции — строго по порядку. Оффсет коммитится вручную только после `ok`, `duplicate` или успешной отправки в DLQ.

### Где может потеряться событие `TripCompletedEvent`

Публикация `TripCompletedEvent` выполняется **после** `COMMIT` транзакции завершения поездки (`finish.Usecase.Execute`). Если брокер недоступен или процесс аварийно завершается в окне между коммитом в PostgreSQL и `ProduceSync` в Kafka, поездка уже переведена в `completed` (клиент получает `200 OK`), а событие **теряется**. Факт потери фиксируется логом уровня `Error` и счётчиком `tripgo.events.published{event_type="trip.completed", result="error"}`. Полностью эта проблема закрывается паттерном **Transactional Outbox** (лабораторная работа 5, вариант A).

### Сквозная трассировка (дополнительное задание 1) и метрики

- Входящие и исходящие gRPC-вызовы пробрасывают `W3C TraceContext` через `otelgrpc` `StatsHandler`.
- Kafka Producer (`internal/infra/kafka/producer.go`) создаёт спан `publish` с атрибутом `messaging.destination.name` и инжектирует `traceparent` в заголовки сообщения через `kafka.HeaderCarrier`.
- Kafka Consumer (`internal/consumer/tripcommands/consumer.go`) извлекает контекст из заголовков и продолжает трейс спаном `consume` → транзакция и запросы в PostgreSQL.
- Метрики: `rpc.server.duration`, `rpc.client.duration`, `messaging.publish.duration`, `tripgo.events.published`, `tripgo.commands.consumed`, `tripgo.consumer.lag`.

## Содержимое курса

| Что | Где |
|---|---|
| Задания, документация, контракты | [`course-go-autumn-2026/course`](https://github.com/course-go-autumn-2026/course) |
| Слайды и записи лекций | [`lections/`](https://github.com/course-go-autumn-2026/course/tree/main/lections) |
| Как оценивают, дедлайны, порядок сдачи | [`homework/docs/grading.md`](https://github.com/course-go-autumn-2026/course/blob/main/homework/docs/grading.md) |
| Локальное окружение и утилита `tripgoctl` | [`course-go-autumn-2026/course-infra`](https://github.com/course-go-autumn-2026/course-infra) |
