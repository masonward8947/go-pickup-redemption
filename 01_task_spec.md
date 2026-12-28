# 社区团购自提点核销服务：功能开发题

## 背景

这是一个虚构的社区团购系统。`order` 服务对外提供全部 API，并保存订单；`pickup` 服务保存自提点和团长信息。`order` 通过 HTTP 调用 `pickup`。初始工程 `02_workspace/` 已支持创建订单、标记到货和查询订单，尚不支持核销。

请在保留现有接口的基础上，新增核销码生成、扫码核销和按自提点查询核销记录的功能。内部目录、存储格式和两个服务之间的数据划分可以自行设计，但必须保留两个独立运行且相互调用的服务。

## 启动约定

候选工程根目录提供 `run.sh`。执行 `bash run.sh` 后，服务在前台运行；收到 SIGTERM 时停止全部服务。

- `PORT`：对外端口，默认 8080，监听 127.0.0.1。
- `PICKUP_PORT`：自提点服务端口，默认 8081，监听 127.0.0.1。
- `DATA_DIR`：持久化目录。目录为空时从 `SEED_FILE` 初始化；已有数据时恢复已有数据。
- `SEED_FILE`：种子 JSON 文件的绝对路径。格式见 `02_workspace/data/seed.json`。验收会使用运行时生成的不同种子数据。
- 只使用 Go 标准库，离线可构建。

所有请求和响应均为 JSON。错误响应为 `{"error":"<错误码>"}`。成功响应可以包含额外字段。

## 保留的接口

订单对象：`id`（字符串）、`pickup_point_id`、`item`、`quantity`（整数）、`status`。状态为 `pending`、`arrived` 或新增的 `redeemed`。

| 接口 | 行为 |
| --- | --- |
| `GET /health` | 两个服务均可用时返回 200，`{"status":"ok"}`。 |
| `GET /pickup-points` | 200，`{"pickup_points":[...]}`，按 `id` 升序。自提点包含 `id`、`name`、`leader`。 |
| `GET /pickup-points/{id}` | 200，返回自提点；不存在返回 404 `pickup_point_not_found`。 |
| `POST /orders` | 请求为 `{"pickup_point_id":"P1","item":"苹果","quantity":2}`。成功返回 201 和新订单，状态 `pending`，`id` 唯一且非空。 |
| `GET /orders/{id}` | 200，返回订单；不存在返回 404 `order_not_found`。 |
| `POST /orders/{id}/arrive` | `pending` 改为 `arrived`，返回 200 和订单。已是 `arrived` 时返回 200，状态不变。不存在返回 404 `order_not_found`。已核销返回 409 `already_redeemed`。 |

创建订单时，`pickup_point_id` 和 `item` 必须是非空白字符串，`quantity` 必须是 1 到 1000 的整数。缺少字段、类型错误、未知字段或 JSON 无效返回 400 `invalid_request`。自提点不存在返回 404 `pickup_point_not_found`。

## 新增接口

### 生成核销码

`POST /orders/{id}/redemption-code`，无请求体。

- 订单不存在：404 `order_not_found`。
- 订单未到货：409 `order_not_arrived`。
- 订单已核销：409 `already_redeemed`。
- 已到货且尚未生成：201，返回 `{"order_id":"...","pickup_point_id":"...","code":"..."}`。
- 已到货且已生成：200，返回同一个核销码。
- 核销码为至少 8 个字符的字符串，不同订单的核销码不同。并发生成同一订单的核销码只能产生一个码，其中一次返回 201，其余返回 200。
- 生成核销码不改变订单状态。

### 扫码核销

`POST /redemptions`，请求为 `{"code":"...","pickup_point_id":"P1"}`。

按以下顺序检查：

1. JSON 无效、未知字段、字段缺失、类型错误或字段为空白：400 `invalid_request`。
2. 核销码不存在：404 `code_not_found`。核销码区分大小写，按原值匹配。
3. 自提点不存在：404 `pickup_point_not_found`。
4. 自提点与订单不符：409 `pickup_point_mismatch`。
5. 已核销：409 `already_redeemed`。

成功返回 201 和核销记录：`{"order_id":"...","pickup_point_id":"...","code":"...","redeemed_at":"..."}`。`redeemed_at` 为 UTC 的 RFC 3339 时间。订单状态同时变为 `redeemed`。

任何失败请求都不得改变订单、核销码或核销记录。同一个核销码并发提交时，只能有一次成功，其余返回 409 `already_redeemed`，并且只产生一条记录。

### 查询核销记录

`GET /pickup-points/{id}/redemptions?date=YYYY-MM-DD&page=1&page_size=20`

- 自提点不存在：404 `pickup_point_not_found`。
- `date` 可选，按 UTC 日期筛选；无效日期返回 400 `invalid_request`。
- `page` 默认 1，必须为正整数；`page_size` 默认 20，范围为 1 到 100。无效分页参数返回 400 `invalid_request`。
- 返回 200：`{"items":[...],"total":N,"page":...,"page_size":...}`。`total` 是筛选后的总数。
- 记录按成功核销的先后顺序排列。没有记录或页码超出范围时，`items` 为 `[]`。

## 持久化与服务依赖

订单、核销码和核销记录在重启后必须保留，已核销的码重启后仍不能再次使用。参考解能够读取初始工程留下的 `DATA_DIR` 数据，以支持从初始版本升级；其他实现不强制兼容初始工程的内部存储格式。

创建订单、生成核销码、核销以及查询核销记录时，需要确认自提点信息。若自提点服务不可用，这些操作应在 10 秒内返回 503 `pickup_unavailable`，且不得改变数据。

## 完成标准

```bash
python3 04_verifier/verify.py --candidate 03_reference_solution
```

验收器只通过外部 HTTP 接口和进程启停检查行为。初始工程可通过 `--mode initial` 检查原有功能。
