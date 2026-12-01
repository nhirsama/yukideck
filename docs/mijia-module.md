# 米家数据看板模块（`mijia`）详细设计方案

## 目标与定位

在 YukiDeck 中接入垂直切片模块 **`mijia`（米家）**，定位为**单账号、纯只读的智能家居数据采集、永久归档与可视化看板**：

- **纯只读、零控制风险**：后端协议层硬约束只调用小米云只读接口，不封装、不暴露任何 `prop/set`、`action`、`run_scene` 等写操作接口。
- **Passport 扫码登录 + 无感续签**：每名 YukiDeck 用户独立绑定 1 个小米账号（BYOC，按 `user_id` 严格隔离）；采用 Xiaomi Passport `longPolling`（`sid=xiaomiio`）异步扫码登录，完整会话套件通过平台 `core/crypto`（见 [architecture.md](./architecture.md)）按用户作用域加密落库，永不向前端或日志输出明文；`serviceToken` 过期时自动使用 `passToken` 无感续签。
- **以实测数据为底座，重点打磨并顺手通用适配**：
  - **米家智能插座 3（`cuco.plug.v3`）**：充分利用云端原生历史——从 `/user/get_user_device_data` 拉取秒级实时功率事件流（`11.2`）、`0.01 kWh` 用电脉冲（`11.1`）与内部温度（`12.2`），并从 `/v2/user/statistics` **不限年限全量回填**（按页向历史回溯直至云端无更早数据，可覆盖 10 年以上）小时/日/月用电量及功率区间；
  - **支持云端 MIoT 属性的路由器及其他设备**（如实测正常的 `xiaomi.router.v3` 及未来新增的传感器/家电）：基于 `miot-spec.org` 自动解析可读属性，支持后台批量定时采点与通用属性卡片展示，并允许用户按需勾选任意数值型属性加入历史采集；
  - **云端 MIoT 拒绝读取的设备**（如实测 `xiaomi.router.ra81` 业务属性返回 `-704002000`）：诚实展示设备在线状态、房间与基础元数据，不渲染误导性的空白曲线。
- **高精度保留 + 永久小时归档（支持 95 分位 P95）**：
  - 原始高频采样点保留近 **30 天**（近 24h / 7d / 30d 直接渲染精准曲线并实时计算任意区间精确 P95）；
  - 超期自动归档为**小时级记录永久保留**（单行同时记录 `sum / avg / min / max / p95 / sample_count`），同时永久保留云端同步的日/月聚合统计，历史数据零丢失。
- **极简克制、复用平台底座**：
  - 时区与模块总开关统一读取 `users.timezone` 与 `users.disabled_modules`，本模块不重复配置；
  - 历史数据回填沿用 [screen-time-module.md](./screen-time-module.md) 的一键异步导入 + 实时进度条体验；
  - 解绑账号时通过二次确认弹窗让用户自主选择是否保留已归档历史数据；
  - 严格遵守单向依赖铁律：后端 `backend/internal/modules/mijia` 与前端 `frontend/src/modules/mijia` 仅依赖 `core/*`，严禁跨模块 import。

---

## 一、小米云协议与实测数据口径

本节所有接口路径、错误码与换算倍率均已通过 `/tmp/mijia-probe` 真机实测验证。

### 1. 异步扫码登录与续签链路

小米 `lp` 长轮询连接最长挂起 300 秒，为避免触发反向代理（Nginx / Cloudflare）或 HTTP Server `WriteTimeout`，前后端解耦为**异步登录会话**：

```mermaid
sequenceDiagram
    participant UI as 前端 (SettingsPanel)
    participant API as 后端 (/api/v1/mijia/auth/qr)
    participant BG as 后台 Goroutine (Session Manager)
    participant XM as 小米 Passport

    UI->>API: POST /auth/qr {country}
    API->>XM: GET /longPolling/loginUrl?sid=xiaomiio&_json=true&qrsize=240
    XM-->>API: {qr, lp, loginUrl, timeout}
    API->>XM: GET {qr} (下载 PNG)
    API->>BG: 启动受控长轮询任务 (带 TTL 与单用户并发上限)
    API-->>UI: {session_id, qr_data_url, login_url, expires_at}
    loop 每 2 秒短轮询
        UI->>API: GET /auth/qr/{session_id}
        API-->>UI: {status: pending | success | expired | failed}
    end
    BG->>XM: GET {lp} (长轮询等待手机确认)
    XM-->>BG: {passToken, userId, cUserId, ssecurity, location, nonce}
    BG->>XM: GET {location}&clientSign=b64(sha1("nonce=...&ssecurity"))
    XM-->>BG: Set-Cookie: serviceToken=...
    BG->>BG: core/crypto.Box 加密保存会话套件 + 异步同步设备目录
    BG-->>API: 标记 session=success
```

- **安全护栏**：
  - 每用户同时最多保留 **1 个**活跃扫码会话（再次发起自动 cancel 旧会话释放 `lp` 连接）；
  - 所有 Passport 响应先剥离 `&&&START&&&` 前缀再解析 JSON，`userId` 兼容 JSON 数字与字符串；
  - `completeServiceLogin` 使用独立 `cookiejar` 与 `CheckRedirect` 捕获重定向链中的 `serviceToken`；
  - 随机生成 16 位 `deviceId` 随会话持久化并在续签与云端调用中始终复用，降低风控概率。
- **无感续签与熔断**：
  - 云端调用返回 HTTP `401` 或业务码 `3 / -3 / 401` 时，按 `user_id` 走 `singleflight` 合并并发续签请求，携 `passToken / userId / deviceId / uDevId` 访问 `/pass/serviceLogin?sid=xiaomiio&_json=true` 换新 `serviceToken` + `ssecurity` 写回 DB 并重试原请求 1 次；
  - 若 `passToken` 已彻底失效，将账号状态置为 `auth_error`、自动暂停后台采集避免反复失败触发风控，并可选通过 `core/messenger`（`Deps.Messenger`）向用户发送一条重新扫码提醒。

### 2. 小米云只读接口清单（RC4 v2 加密协议）

云端域名按账号区域映射：`cn` → `https://api.io.mi.com/app`，其他区域（`sg`/`de`/`us`/`ru`）→ `https://<country>.api.io.mi.com/app`。所有请求使用 `ENCRYPT-RC4`（1024 字节初始密钥流丢弃 + SHA-256 `signedNonce` + SHA-1 签名）。

| 接口路径 | 用途 | 实测结论与注意事项 |
| :--- | :--- | :--- |
| `POST /v2/homeroom/gethome` | 拉取家庭、房间及设备归属关系 | 获取家庭名称、`roomlist` 与 `dids` 映射 |
| `POST /v2/home/device_list_page` | 拉取智能设备目录（分页） | **优于 `/home/device_list`**：直接携带准确的 `spec_type`，并自动过滤手机节点（`mphone.phone.online`） |
| `POST /v2/home/consumable_items` | 拉取家庭耗材剩余寿命 | 净水器滤芯、空净滤网、扫地机刷头等（无耗材时返回空列表） |
| `POST /miotspec/prop/get` | 批量读取设备 MIoT 属性 | 单次最多打包 15 个 `{did, siid, piid}`；记录返回 `code` 以区分可读属性与设备拒绝（如 `-704002000`） |
| `POST /user/get_user_device_data` | 拉取设备属性变更事件流 | 插座 3 的 `11.2`（秒级实时功率 W）、`11.1`（每 `0.01 kWh` 脉冲）、`12.2`（内部温度 ℃）均在此保存高频原始记录 |
| `POST /v2/user/statistics` | 拉取云端日/月聚合统计 | 支持 `stat_day_v3` 与 `stat_month_v3`（`stat_hour_v3` 实测返回 `code -8`）；插座 3 的 `11.1` 单位为 **`0.01 kWh`**，返回 `[229]` 即 `2.29 kWh`；`11.2` 的 `stat_day_v3` 按每小时返回 `[min_W, max_W]`，已实测覆盖历史多年数据 |
| `GET https://miot-spec.org/miot-spec-v2/instance?type=<spec_type>` | 公开设备规格元数据 | 解析 `services[].iid`、`properties[].iid`、`access` 数组、单位与枚举，进程内内存缓存 |
| 公开产品图源（`home.miot-spec.com/spec/<model>` 等） | 获取小米官方设备实物图 URL | `icon_url` 随设备落库，后端提供带长缓存头的代理端点 `/api/v1/mijia/icon/{model}`，加载失败时前端自动回退矢量图标 |

---

## 二、同步、全量历史回填与归档机制

### 1. 四条数据链路（各司其职、对云端温和）

```mermaid
flowchart TD
    subgraph Poll["链路 A：后台轻量定时采集 (core/scheduler：mijia:collect + mijia:daily-sync)"]
        P1["mijia:collect (单任务统一调度，按用户单锁)：\n· 满 poll_interval (默认 2m) 批量 /miotspec/prop/get\n· 满 15m 增量 /user/get_user_device_data (11.1/11.2/12.2)"] --> Raw["写入 mijia_metric_samples"]
        P3["mijia:daily-sync (每日 1 次)：\n同步设备目录 / 耗材 / 最近 14 天云端 statistics"] --> Meta["更新设备表 & mijia_metric_rollups"]
    end

    subgraph Visit["链路 B：进页面按需静默刷新"]
        V1["打开 /mijia (先立即渲染本地 PG 数据)"] --> V2["静默 POST /api/v1/mijia/sync\n(2 分钟冷却防抖)"]
        V2 --> Raw
    end

    subgraph History["链路 C：设置页「同步历史数据」(不限年限全量回填)"]
        H1["点击「同步历史数据」\nPOST /api/v1/mijia/history-import"] --> H2["按时间倒序分页回溯\nstat_month_v3 & stat_day_v3\n直至云端返回空 (无 1 年限制，支持 10 年+)"]
        H2 --> H3["按时间倒序分页回溯\nget_user_device_data (11.1 / 11.2 / 12.2)\n直至云端最早保留点"]
        H3 --> H4["幂等 UPSERT rollups & samples\n并即时聚合缺失的小时桶"]
    end

    subgraph Archive["链路 D：每日归档与保留清理"]
        A1["每日凌晨扫描 > 30 天的原始采样点"] --> A2["按自然小时聚合\nsum / avg / min / max / p95 / count"]
        A2 --> A3["写入 mijia_metric_rollups (永久保留)\n清理已归档的 > 30 天原始点"]
    end
```

### 2. 全量历史回填（不限制历史年限）

对齐 [screen-time-module.md](./screen-time-module.md) 的异步历史导入体验，设置页提供一键**「同步历史数据」**按钮与实时进度条：

1. **无人工年份上限，向历史分页拉到头为止**：
   - 对具备用电/功率统计能力的设备（如 `cuco.plug.v3`）：
     - **`stat_month_v3`**（`key=11.1` 用电量、`key=11.2` 月功率 `[min, max]`）：从当前时间往前按 `limit=300` 翻页（每次 `time_end = oldest_time - 1`，单页可覆盖 25 年月度数据），直到云端返回空数组或达到安全护栏（最多 100 页防死循环，轻松覆盖 **10~20 年**）。
     - **`stat_day_v3`**（`key=11.1` 每日用电量、`key=11.2` 每小时功率 `[min, max]`）：同样按 `limit=300` 逐页向历史回溯（每页约 300 天 / 300 小时），每次请求间隔 **300ms** 温和限速避免触发云端 `sds throttle`，直至连续返回空数组为止。
     - **`get_user_device_data`**（`11.1` `0.01 kWh` 脉冲、`11.2` 秒级功率、`12.2` 温度）：按 `limit=300` 向历史倒序分页，把小米云端仍保留的所有原始事件全部拉回本地并落库；其中 `11.1` 脉冲按自然小时累加生成精确**小时用电量**，`11.2` 秒级点写入原始采样表并同时刷新对应小时的 `avg / min / max / p95`。
2. **幂等与断点续拉**：
   - 所有落库均采用唯一键 `UPSERT`（原始点按 `(user_id, did, metric_key, sampled_at)` 去重，聚合桶按 `(user_id, did, metric_key, granularity, bucket_at)` 覆盖更新），多次执行完全幂等，可随时补齐因登录过期造成的历史缺口。
   - 前端轮询 `GET /api/v1/mijia/history-import` 展示实时阶段、当前设备、已回溯最早日期、已写入记录数与异常信息。

### 3. 小时级归档与 P95 计算口径

| 指标类别 | 代表指标 (`metric_key`) | 原始点保留期 | 小时归档 (`mijia_metric_rollups`) 计算方式 | 长跨度聚合口径（按日 / 按月展示） |
| :--- | :--- | :--- | :--- | :--- |
| **累计/增量型** | `energy_kwh`（用电量，单位 `kWh`，原始值 `× 0.01`） | 30 天（脉冲） | `sum_val = SUM(delta_kwh)` | 直接叠加求和（优先使用云端 `stat_day_v3` / `stat_month_v3` 权威总值，小时视图使用 `11.1` 脉冲汇总） |
| **瞬时状态型（Gauge）** | `electric_power_w`（功率 W）、`temperature_c`（温度 ℃）、`download_speed_bps`（下载速率 B/s）、`upload_speed_bps`、`connected_devices`（终端数） | 30 天 | PostgreSQL 一次聚合算出 `avg_val`、`min_val`、`max_val`、`p95_val = PERCENTILE_CONT(0.95) WITHIN GROUP (ORDER BY value_num)`、`sample_count` | 近 30 天内直查原始点精确计算任意区间 `avg / p95 / max / min`；超 30 天读小时归档，`avg` 按 `sample_count` 加权平均，`max/min` 取极值，`p95` 取区间内小时 P95（注：云端 `stat_day_v3` `11.2` 仅有 `[min, max]` 时，`min_val`/`max_val` 落库、`avg_val`/`p95_val` 为 `NULL`，前端自动只画区间带不造假值） |

- **离线/失败不补 0**：设备离线或属性返回非 0 错误码时，**绝不写入 `0`**，避免功率或在线终端数曲线出现虚假掉底尖刺；图表开启 `connectNulls={false}` 展示真实断点。

---

## 三、数据模型（4 张模块自治表）

迁移文件位于 `backend/internal/modules/mijia/migrations/001_mijia.sql`，4 张表全部严格按 `user_id` 隔离（`miot-spec` 规格元数据采用进程内存缓存，不额外建库表）：

### 1. `mijia_accounts`（用户小米账号凭证与同步状态表，每用户最多 1 行）

```sql
CREATE TABLE IF NOT EXISTS mijia_accounts (
    user_id                BIGINT PRIMARY KEY REFERENCES users(id) ON DELETE CASCADE,
    xiaomi_uid             TEXT NOT NULL DEFAULT '',
    country                TEXT NOT NULL DEFAULT 'cn' CHECK (country IN ('cn', 'sg', 'de', 'us', 'ru')),
    credentials_enc        TEXT NOT NULL DEFAULT '', -- 经 core/crypto 按 user:<id>:mijia 作用域加密的会话 JSON
    consumables_snapshot   JSONB NOT NULL DEFAULT '[]'::jsonb, -- 最近同步的家庭耗材列表快照（无耗材时为空数组）
    poll_interval_seconds  INT NOT NULL DEFAULT 120 CHECK (poll_interval_seconds >= 60 AND poll_interval_seconds <= 3600),
    raw_retention_days     INT NOT NULL DEFAULT 30 CHECK (raw_retention_days >= 7 AND raw_retention_days <= 365),
    status                 TEXT NOT NULL DEFAULT 'disconnected' CHECK (status IN ('disconnected', 'active', 'auth_error', 'error')),
    last_error             TEXT NOT NULL DEFAULT '',
    last_device_sync_at    TIMESTAMPTZ,
    last_poll_at           TIMESTAMPTZ,
    last_event_sync_at     TIMESTAMPTZ,
    last_stat_sync_at      TIMESTAMPTZ,
    history_imported_at    TIMESTAMPTZ,
    created_at             TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at             TIMESTAMPTZ NOT NULL DEFAULT NOW()
);
```

> 说明：解绑账号且用户选择「保留历史数据」时，清空 `credentials_enc` 并将 `status` 置为 `disconnected`，其余设备与历史表原样保留，前端仍可正常只读浏览全部图表；用户选择「同时清空历史数据」时，在一个事务内同步删除该用户在 `mijia_devices`、`mijia_metric_samples`、`mijia_metric_rollups` 与 `mijia_accounts` 的全部记录。

### 2. `mijia_devices`（设备目录与最新属性快照表）

```sql
CREATE TABLE IF NOT EXISTS mijia_devices (
    user_id            BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    did                TEXT NOT NULL,
    name               TEXT NOT NULL DEFAULT '',
    model              TEXT NOT NULL DEFAULT '',
    spec_type          TEXT NOT NULL DEFAULT '',
    category           TEXT NOT NULL DEFAULT 'unknown', -- plug / router / sensor / light / climate / appliance / unknown
    icon_url           TEXT NOT NULL DEFAULT '',        -- 小米官方产品实物图 URL（拉取失败为空，前端回退矢量图标）
    home_id            TEXT NOT NULL DEFAULT '',
    home_name          TEXT NOT NULL DEFAULT '',
    room_id            TEXT NOT NULL DEFAULT '',
    room_name          TEXT NOT NULL DEFAULT '',
    is_online          BOOLEAN NOT NULL DEFAULT FALSE,
    rssi               INT,
    firmware_version   TEXT NOT NULL DEFAULT '',
    local_ip           TEXT NOT NULL DEFAULT '',
    ssid               TEXT NOT NULL DEFAULT '',
    poll_metrics       JSONB NOT NULL DEFAULT '[]'::jsonb, -- 已开启后台采集的指标定义 [{metric_key, siid, piid, unit, scale, kind}]
    latest_properties  JSONB NOT NULL DEFAULT '[]'::jsonb, -- 最近一次读取的全部非敏感只读 MIoT 属性快照
    last_seen_at       TIMESTAMPTZ,
    updated_at         TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (user_id, did)
);

CREATE INDEX IF NOT EXISTS idx_mijia_devices_user_online
    ON mijia_devices(user_id, is_online DESC, name ASC);
```

### 3. `mijia_metric_samples`（原始高频采样与云端事件流表，默认滚动保留 30 天）

```sql
CREATE TABLE IF NOT EXISTS mijia_metric_samples (
    user_id     BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    did         TEXT NOT NULL,
    metric_key  TEXT NOT NULL,  -- 如 electric_power_w / energy_pulse_kwh / temperature_c / download_speed_bps / connected_devices / prop_<siid>_<piid>
    sampled_at  TIMESTAMPTZ NOT NULL,
    value_num   DOUBLE PRECISION NOT NULL,
    source      TEXT NOT NULL DEFAULT 'poll' CHECK (source IN ('poll', 'cloud_event')),
    PRIMARY KEY (user_id, did, metric_key, sampled_at)
);

CREATE INDEX IF NOT EXISTS idx_mijia_samples_lookup
    ON mijia_metric_samples(user_id, did, metric_key, sampled_at DESC);
```

### 4. `mijia_metric_rollups`（小时 / 日 / 月永久归档统计表，永不过期）

```sql
CREATE TABLE IF NOT EXISTS mijia_metric_rollups (
    user_id       BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    did           TEXT NOT NULL,
    metric_key    TEXT NOT NULL,
    granularity   TEXT NOT NULL CHECK (granularity IN ('hour', 'day', 'month')),
    bucket_at     TIMESTAMPTZ NOT NULL, -- UTC 整点 / 用户时区自然日 00:00 / 自然月 1 日 00:00
    sum_val       DOUBLE PRECISION,
    avg_val       DOUBLE PRECISION,
    min_val       DOUBLE PRECISION,
    max_val       DOUBLE PRECISION,
    p95_val       DOUBLE PRECISION,
    sample_count  INT NOT NULL DEFAULT 0 CHECK (sample_count >= 0),
    source        TEXT NOT NULL DEFAULT 'rollup' CHECK (source IN ('rollup', 'cloud_stat')),
    updated_at    TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    PRIMARY KEY (user_id, did, metric_key, granularity, bucket_at)
);

CREATE INDEX IF NOT EXISTS idx_mijia_rollups_lookup
    ON mijia_metric_rollups(user_id, did, metric_key, granularity, bucket_at DESC);
```

---

## 四、后端权限声明与 HTTP 接口（`/api/v1/mijia/*`）

模块 ID：`mijia`，路由挂载于 `/api/v1/mijia`。所有对外 DTO 统一收敛至 `backend/internal/modules/mijia/dto.go`，运行 `make gen` 生成 `sqlcgen/` 与 `frontend/src/modules/mijia/api.gen.ts`。

### 声明的 API Key 权限（`RegisterPermissions`）

- `mijia:read`：允许读取账号连接摘要（脱敏）、设备列表、单设备属性快照、耗材列表、用电量/功率/通用指标历史曲线与统计汇总（不含扫码登录、解绑账号、修改采集配置与触发历史导入）。

### 接口清单

| 方法与路径 | 允许鉴权 | API Key 权限 | 说明 |
| :--- | :--- | :--- | :--- |
| `GET /api/v1/mijia/account` | Cookie / Bearer | `mijia:read` | 获取账号绑定状态（`status`、脱敏 `xiaomi_uid`、`country`、各项最近同步时间、历史导入时间、是否存在保留的历史数据、轮询间隔等） |
| `POST /api/v1/mijia/auth/qr` | 仅 OIDC Cookie | — | 发起异步扫码登录会话（请求 `{country}`），立即返回 `{session_id, qr_data_url, login_url, expires_at}` |
| `GET /api/v1/mijia/auth/qr/{sessionID}` | 仅 OIDC Cookie | — | 短轮询扫码登录进度（`pending` / `success` / `expired` / `failed`） |
| `DELETE /api/v1/mijia/auth/qr/{sessionID}` | 仅 OIDC Cookie | — | 主动取消扫码会话并释放后台长轮询连接 |
| `DELETE /api/v1/mijia/account` | 仅 OIDC Cookie | — | 解绑小米账号；支持 query `?purge_data=true\|false`（默认 `false` 保留设备与历史数据，`true` 彻底清空） |
| `PATCH /api/v1/mijia/account/settings` | 仅 OIDC Cookie | — | 更新可选运行参数（如 `poll_interval_seconds`、`raw_retention_days`） |
| `GET /api/v1/mijia/overview` | Cookie / Bearer | `mijia:read` | 看板顶层总览（在线/离线设备数、今日/本月总用电量、当前总实时功率、最近功率峰值、低寿命耗材计数、同步状态） |
| `GET /api/v1/mijia/devices` | Cookie / Bearer | `mijia:read` | 设备列表（按家庭/房间分组信息、官方图标代理路径、矢量兜底品类、在线状态、RSSI、关键摘要指标） |
| `GET /api/v1/mijia/devices/{did}` | Cookie / Bearer | `mijia:read` | 单设备详情：全部非敏感只读 MIoT 属性快照（按服务分组）、当前已勾选的定时采集指标列表及可用图表能力清单 |
| `PUT /api/v1/mijia/devices/{did}/poll-metrics` | 仅 OIDC Cookie | — | 通用扩展：自定义勾选/取消该设备的哪些数值型可读 MIoT 属性参与后台定时采集 |
| `GET /api/v1/mijia/devices/{did}/series` | Cookie / Bearer | `mijia:read` | 统一时序图表查询接口：参数 `metric`、`start`、`end`、`granularity`（`auto` / `raw` / `hour` / `day` / `month`）；自动无缝拼接原始点与小时/日/月归档，并返回区间摘要（`total / avg / min / max / p95`） |
| `GET /api/v1/mijia/devices/{did}/heatmap` | Cookie / Bearer | `mijia:read` | 设备年度日级热力图（如插座每日用电量热力图，支持 `year=YYYY` 或滚动 365 天，直接复用前端 `HeatmapRangeOverlay`） |
| `GET /api/v1/mijia/consumables` | Cookie / Bearer | `mijia:read` | 家庭耗材寿命列表（仅在存在耗材数据时于看板展示） |
| `POST /api/v1/mijia/sync` | 仅 OIDC Cookie | — | 进页面静默增量刷新（带 2 分钟冷却；传 `force=true` 可立即刷新，带 15 秒防抖护栏） |
| `POST /api/v1/mijia/history-import` | 仅 OIDC Cookie | — | 启动全量历史数据同步（不限年限分页拉取云端所有历史用电、功率区间与保留事件） |
| `GET /api/v1/mijia/history-import` | 仅 OIDC Cookie | — | 轮询全量历史同步的实时阶段、当前设备、回溯最早日期、已写入条数与进度 |
| `GET /api/v1/mijia/icon/{model}` | Cookie / Bearer | `mijia:read` | 代理并长缓存（`Cache-Control: public, max-age=604800`）小米官方设备产品实物图，拉取失败返回 `404` 交由前端优雅回退矢量图标 |

---

## 五、前端界面与可视化设计（`frontend/src/modules/mijia`）

新增前端依赖：**`recharts`**（响应式交互图表）与 **`@mdi/js` + `@mdi/react`**（Home Assistant 同款智能家居矢量图标兜底），整体延续 YukiDeck Light Snow 极简视觉体系。

### 1. 设备图标组件（`DeviceIcon.tsx`）

- 优先加载 `/api/v1/mijia/icon/{model}` 展示小米官方真实产品图（白底圆角缩略图）；
- 图片 `onError` 或型号尚未缓存到实物图时，自动按 `category` / `spec_type` 回退到 `@mdi/js` 精准图标（如 `mdiPowerSocketAu` / `mdiRouterWireless` / `mdiThermometer` / `mdiLightbulbOutline` / `mdiAirConditioner` / `mdiAirPurifier` / `mdiRobotVacuum` 等）或 `lucide-react` 通用图标。

### 2. 主看板（`/mijia`）

- **三种顶层状态**：
  1. **从未绑定且无历史数据**：引导卡片，说明纯只读与扫码流程，一键跳转「设置 → 米家」扫码绑定；
  2. **已解绑但保留历史数据**：顶部展示轻量提示条（「当前未绑定小米账号，正在只读浏览已归档历史数据 · 重新扫码绑定」），下方所有图表完整可交互；
  3. **已绑定正常态**：进入页面先渲染本地 PG 数据，同时静默调用 `POST /api/v1/mijia/sync` 拉取最新增量；若账号 `auth_error`，顶部展示醒目重登提示。
- **顶部总览卡（4 张）**：
  1. **设备在线率**：在线 / 总设备数（附 Wi-Fi 信号摘要）；
  2. **当前实时功率**：全部计量插座实时功率合计（W）+ 插座内部温度；
  3. **今日用电量**：当日累计 `kWh` + 对比昨日变化；
  4. **本月 / 累计总用电**：当月 `kWh` + 历史已归档总计 `kWh`（覆盖全部同步年限）。
- **设备卡片栏（点击切换下方图表焦点设备）**：
  - 展示每台设备的官方实物图（或矢量兜底）、名称、房间、在线徽章与核心实时指标：
    - **米家智能插座 3**：实时 `W`、今日 `kWh`、内部温度 `℃`、开关状态、RSSI；
    - **Xiaomi-354（小米路由器 3）**：在线状态、下载速率、在线终端数；
    - **宿舍（Redmi AX3000）**：在线状态与平台型号卡片（明确标注「该型号云端 MIoT 暂未开放实时指标」）；
    - **其他通用设备**：展示前 2~3 个可读数值属性摘要。
- **重点可视化图表区（基于 `Recharts`）**：
  1. **用电量统计柱状图（`BarChart`）**：
     - 支持切换 `按小时`（近 7/30 天脉冲聚合）/ `按天` / `按月`，时间范围支持 `近 7 天` / `近 30 天` / `近 1 年` / **`全部历史`**（完整呈现 10 年级数据，跨度大时自动配合缩放/年份切换）；
     - Hover Tooltip 展示精确用电量（`kWh`）与日均/月均参考线。
  2. **实时功率 & 归档趋势图（`ComposedChart`）**：
     - **近 24h / 7d / 30d**：直接绘制秒级/原始实时功率折线 + 面积图，顶部指标胶囊展示区间 **`平均 / P95 / 峰值 / 谷值`**；
     - **超 30 天 / 长期视图**：自动切换小时归档数据，主折线画 **`avg`（或切换 `p95`）**，背景叠加浅色 **`min ~ max` 区间带**，Tooltip 完整显示该小时的均值、P95、峰值与谷值。
  3. **用电年度热力图**：复用平台 [HeatmapRangeOverlay.tsx](file:///home/ling/Documents/code/yukideck/frontend/src/components/HeatmapRangeOverlay.tsx)，支持切换任意历史年份查看每日用电强度。
  4. **路由器 / 通用设备时序图（`AreaChart` / `ComposedChart`）**：
     - 针对 `Xiaomi-354` 等有可读数值属性的设备，自动按指标渲染下载速率（含 P95）/ 在线终端数 / 温度等曲线。
  5. **全部只读属性抽屉/折叠面板（通用适配）**：
     - 按 `miot-spec` 服务分组列出该设备全部可读属性（含单位、取值说明、错误码）；
     - 数值型且 `code=0` 的属性右侧提供开关，用户可一键将其加入/移出后台定时采集。

### 3. 统一设置页 Tab（`MijiaSettingsPanel`）

挂载于系统设置页「米家」Tab：
- **未绑定态**：选择区域（默认 `cn` 中国大陆）+ **「扫码绑定小米账号」** 按钮 → 展开二维码卡片（展示高清 QR 码 + 倒计时 + 手机扫码确认提示），扫码成功后自动完成绑定并触发首次设备同步。
- **已绑定态**：
  - 状态摘要：小米 UID（脱敏）、区域、连接状态、最近同步时间、历史导入时间；
  - 轻量采集设置：轮询间隔（默认 `120s`，可选 `60s / 120s / 300s / 600s`）与原始点保留天数（默认 `30 天`，超期自动小时归档永久保留）；
  - 操作按钮：
    - **「同步历史数据」**：一键触发不限年限全量历史回填，下方实时展示阶段、当前设备、已回溯最早日期与进度条；
    - **「重新扫码登录」**：凭据失效时一键刷新登录态，不动历史数据；
    - **「解绑账号」**：弹出确认弹窗，包含勾选框 **「同时清空已同步的设备与所有历史数据」**（默认不勾选），明确提示两种选择的后果。

---

## 六、实施步骤与验证清单

实施严格遵循 [module-guide.md](./module-guide.md)：

1. **Step 1：后端模块骨架与核心协议层（`backend/internal/modules/mijia/`）**
   - 迁移 `migrations/001_mijia.sql` + `queries.sql` + `backend/sqlc.yaml` 生成 `sqlcgen/`；
   - 独立封装 `protocol.go` / `client.go`（Passport 扫码、无感续签、RC4 v2 加密客户端、`miot-spec` 解析、官方产品图解析，严格只读无写接口）；
   - 实现 `service.go`（异步扫码会话管理、全量历史不限年限分页导入、`mijia:collect` 统一采集任务与 `mijia:daily-sync` 每日归档清理任务、小时级 `avg/min/max/p95` 归档与 30 天原始点清理、解绑保留/清空双分支）、`handler.go`、`dto.go`、`module.go`；
   - 在 `backend/internal/app/registry.go` 注册 `mijia.New(deps)`，更新 `backend/tygo.yaml` 并执行 `make gen`。
2. **Step 2：前端模块与图表实现（`frontend/src/modules/mijia/`）**
   - 安装 `recharts`、`@mdi/js`、`@mdi/react`；
   - 实现 `api.ts`、`DeviceIcon.tsx`、`MijiaPage.tsx`（总览卡 + 设备切换栏 + 用电量柱状图 + 功率/P95 复合曲线 + 年度热力图 + 通用属性表）、`MijiaSettingsPanel.tsx`（扫码登录、全量历史同步进度条、解绑双选弹窗）及 `index.tsx`；
   - 在 `frontend/src/modules/index.ts` 注册模块。
3. **Step 3：测试与验收**
   - 后端单元测试覆盖：Passport 前缀剥离与数字 `userId` 解析、`clientSign` / `signedNonce` / RC4 1024-drop 加解密、自动续签 `singleflight` 与 `auth_error` 熔断、不限年限历史分页终止与防死循环护栏、小时级 P95 归档与离线不补 0、解绑保留 vs 清空、多用户 `user_id` 隔离；
   - 运行 `cd backend && go test -race ./...`（含 `TestNoCrossModuleImports`）；
   - 运行 `cd frontend && pnpm typecheck && pnpm build`；
   - 真机扫码端到端验收：绑定账号 → 一键全量回填插座 3 历史 → 验证图表、小时 P95、设备实物图/矢量兜底与解绑保留历史流程。
