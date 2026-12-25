# 服务器探针模块（`probe`）后端接口与数据库设计方案

## 目标与定位

在 YukiDeck 中接入垂直切片模块 **`probe`（服务器探针）**，对标 `monitor-probe`（极简探针）的**纯单向上报、无状态 Agent、高安全隔离**理念，聚焦服务器硬件参数、物理内存（不含 Swap）、物理磁盘用量、网络速率与**跨重启持久化流量**、硬件温度与功率的实时展示及历史时序查询：

- **纯单向通信、零下行控制**：探针仅主动向 `/api/v1/probe/nodes/{node_id}/report` 推送状态心跳；服务端不下发任何指令、不实现远程终端或自动更新。
- **鉴权完全复用底座全局 API Key**：不另建独立 Token 表；注册 `probe:report`（支持绑定单 `node_id` 最小权限或 `*` 通配自动注册）与 `probe:read`，所有接口仅接受 OIDC Session Cookie 或 `Authorization: Bearer ydk_...` Header，拒绝 URL Query 传 Key。
- **无状态 Agent + 服务端流量账本**：探针不在被控机落盘状态文件，仅上报内核 `boot_id` 与本次开机网卡原始字节计数；跨探针重启、宿主机重启及服务端重启的流量累加与手动校准全部由服务端完成。
- **三层时序存储（实时丝滑且低写放大）**：
  - **Tier 0（内存态）**：最新实时快照（SSE 节流广播）+ 近 **1 小时**秒级内存环形缓冲（零 SQL 支撑近 1 小时精细曲线）；
  - **Tier 1（PostgreSQL 分钟级表）**：服务端内存每 **60 秒**聚合刷库 1 次，滚动保留 **30 天**；
  - **Tier 2（PostgreSQL 小时级归档表）**：按自然小时聚合并永久保留（记录均值/峰值及每小时精确流量增量）。
- **低频双栈 IP 与归属地缓存**：探针仅在启动及每 6 小时低频自检出口 `IPv4 / IPv6`；服务端仅在**节点首次上报或公网 IP 变更**时异步查询一次 GeoIP 并落库缓存，同时支持用户手动覆盖地区；常规列表与 SSE 默认对公网 IP 脱敏。
- **严格模块边界**：后端位于 `backend/internal/modules/probe`，仅依赖 `internal/core/*`，严禁跨模块 import，不接入 `core/messenger` 告警推送。

---

## 一、核心服务端处理规则

### 1. 跨重启流量累加与校准算法（`boot_id` 锚定）

探针每次心跳上报 `network.boot_id`（Linux `/proc/sys/kernel/random/boot_id`）及有效物理网卡自本次开机以来的累计原始读数 `(boot_rx_bytes, boot_tx_bytes)`。服务端为每个 `(user_id, node_id)` 在内存（并定期同步至 `probe_nodes` 表）维护 `(last_boot_id, last_boot_rx_bytes, last_boot_tx_bytes, total_rx_bytes, total_tx_bytes)`：

1. **新节点首次收到上报（`last_boot_id = ''`）**：
   - 若 `traffic_reset_at IS NULL`（未预先手动设定初始流量）：初始化 `total_rx_bytes = boot_rx_bytes`、`total_tx_bytes = boot_tx_bytes`；
   - 若 `traffic_reset_at IS NOT NULL`（上线前已预填初始基数）：保持预设 `total_rx_bytes / total_tx_bytes` 不变；
   - 记录锚点 `last_boot_id = boot_id`、`last_boot_rx_bytes = boot_rx_bytes`、`last_boot_tx_bytes = boot_tx_bytes`，当次时序增量记为 `Δrx = 0, Δtx = 0`。
2. **同一开机周期常规累加（`boot_id == last_boot_id` 且 `boot_rx_bytes >= last_boot_rx_bytes`）**：
   - `Δrx = boot_rx_bytes - last_boot_rx_bytes`（`tx` 同理）；
   - `total_rx_bytes += Δrx`，更新 `last_boot_rx_bytes = boot_rx_bytes`，并将 `Δrx` 计入当前分钟桶的 `net_rx_bytes_delta`。
   - **容错效果**：探针进程重启、短暂断网重连、或 YukiDeck 服务端停机重启后，只要宿主机未重启，停机窗口内产生的流量均通过首包差值自动补齐，不丢不重。
3. **宿主机重启或网卡计数回退（`boot_id != last_boot_id` 或单通道 `boot_rx_bytes < last_boot_rx_bytes`）**：
   - 上一周期流量已在重启前最后一次心跳入账；新周期直接取 `Δrx = boot_rx_bytes`，累加 `total_rx_bytes += Δrx`，切换锚点为新的 `boot_id` 与 `boot_rx_bytes`，并计入当前分钟桶 `net_rx_bytes_delta`。
4. **手动清零或校准流量基数**：
   - 仅将 `total_rx_bytes / total_tx_bytes` 覆写为目标值（清零即 `0`）并更新 `traffic_reset_at = NOW()`，**保持当前 `last_boot_id` 与 `last_boot_rx/tx_bytes` 锚点不变**，确保下一包心跳仅累加校准时刻之后的真实增量。

### 2. IP 判定、归属地异步缓存与脱敏规则

1. **出口 IP 提取与内网识别**：
   - 优先读取探针低频自检上报的 `endpoints.public_ipv4` 与 `endpoints.public_ipv6`（经 `netip.ParseAddr` 校验合法且非 `httpx.IsBlockedIP` 保留/私网地址）；
   - 若探针未上报公网 IP（如受限内网无法访问公网自检源），回退检查 HTTP 连接 `httpx.ClientIP(r)`：若为合法公网 IP 则作为对应协议栈出口 IP，若为私网/回环地址则置 `is_lan = true`。
2. **按变更触发的单次 GeoIP 解析**：
   - 选取解析目标 IP `target_ip`（优先 `public_ipv4`，无 v4 时取 `public_ipv6`）；
   - 仅当 `target_ip != ''` 且 **`target_ip != probe_nodes.geo_ip_resolved`** 时，后台异步通过 `httpx.NewSafeHTTPClient(5s)` 查询免 Key GeoIP 数据源（主源 `https://api.ip.sb/geoip/{ip}`，备源 `https://ipwho.is/{ip}`，响应体上限 `64 KiB`），合并格式化为单一可读地区字段 `geo_region`（如 `中国香港`、`日本 · Tokyo`、`美国 · Los Angeles`）及 `geo_asn`、`geo_updated_at` 落库；
   - IP 未变化时**零外部请求**；用户配置了 `custom_region` 时，接口输出的生效地区字段优先采用自定义值。
3. **传输脱敏规则**：
   - 列表快照（`GET /nodes`）与 SSE 流（`GET /stream`）**永不下发明文 IP**，仅返回生效地区信息、`has_ipv4` / `has_ipv6` / `is_lan` 布尔标识及脱敏串（IPv4 保留前两段如 `203.0.*.*`，IPv6 保留前两个 16 位块如 `2400:8902::*`）；
   - 明文 `public_ipv4` / `public_ipv6` 仅在单节点详情接口 `GET /nodes/{node_id}?reveal_ip=true` 且调用方为 **OIDC 浏览器会话**（拒绝 API Key）时返回。

### 3. 内存态刷新、批量落库与后台归档任务

- **在线判定**：`now - last_seen_at <= 12s` 视为 `online: true`（适配默认 3s 心跳并容忍最多 3 次网络抖动），超时自动转为离线（无需写库即可在读取和 SSE 帧中实时反映）。
- **低频持久化刷盘**：
  - 节点首次自动注册、静态硬件摘要（主机名/OS/内核/CPU/内存总量/物理盘拓扑）或出口 IP 发生变化时，立即 `UPSERT probe_nodes`；
  - 常规高频心跳仅更新进程内存；后台每 **60 秒**（以及服务端优雅停机 `Shutdown` 时）在一个批次内：
    1. 将内存中有变动的节点流量账本、`physical_disks` 最新用量快照与 `last_seen_at` 批量刷写至 `probe_nodes`；
    2. 将刚结束的上一自然分钟内存聚合桶批量 `INSERT ... ON CONFLICT DO UPDATE` 写入 `probe_metric_samples`。
- **小时归档与过期清理（`RegisterJobs` → `probe:rollup-and-purge`）**：
  - 每 15 分钟增量将最近已完成自然小时的 `probe_metric_samples` 聚合 `UPSERT` 至 `probe_metric_hourly`，并清理 `bucket_at < NOW() - INTERVAL '30 days'` 的超期分钟记录；
  - 若某节点离线或无温度/功率传感器，对应时段**不写假 `0` 行**，传感器缺失列保持 `NULL`。
- **用户级模块开关联动**：若用户在平台通用偏好 `users.disabled_modules` 中停用了 `probe`，`POST /nodes/{node_id}/report` 直接返回 HTTP `403`（`code: "module_disabled"`），不写入新采样点但完整保留存量历史数据。

---

## 二、PostgreSQL 数据库设计（3 张模块自治表）

迁移文件路径：`backend/internal/modules/probe/migrations/001_probe.sql`。全部表严格以 `user_id` 隔离并级联关联 `users(id)`。

### 1. `probe_nodes`（节点元数据、硬件规格、GeoIP 缓存与流量账本表）

```sql
CREATE TABLE IF NOT EXISTS probe_nodes (
    user_id              BIGINT NOT NULL REFERENCES users(id) ON DELETE CASCADE,
    node_id              TEXT NOT NULL CHECK (node_id ~ '^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$'),
    name                 TEXT NOT NULL DEFAULT '',
    sort_order           INT NOT NULL DEFAULT 0,

    -- 静态硬件与系统参数
    hostname             TEXT NOT NULL DEFAULT '',
    os_distro            TEXT NOT NULL DEFAULT '',
    kernel_version       TEXT NOT NULL DEFAULT '',
    arch                 TEXT NOT NULL DEFAULT '',
    cpu_model            TEXT NOT NULL DEFAULT '',
    cpu_cores            INT NOT NULL DEFAULT 0 CHECK (cpu_cores >= 0),
    gpu_model            TEXT NOT NULL DEFAULT '',
    mem_total_bytes      BIGINT NOT NULL DEFAULT 0 CHECK (mem_total_bytes >= 0),
    disk_total_bytes     BIGINT NOT NULL DEFAULT 0 CHECK (disk_total_bytes >= 0),
    disk_used_bytes      BIGINT NOT NULL DEFAULT 0 CHECK (disk_used_bytes >= 0),
    physical_disks       JSONB NOT NULL DEFAULT '[]'::jsonb,
    agent_version        TEXT NOT NULL DEFAULT '',

    -- 公网 IP、自动 GeoIP 缓存与手动地区覆盖
    public_ipv4          TEXT NOT NULL DEFAULT '',
    public_ipv6          TEXT NOT NULL DEFAULT '',
    is_lan               BOOLEAN NOT NULL DEFAULT FALSE,
    geo_ip_resolved      TEXT NOT NULL DEFAULT '',
    geo_country_code     TEXT NOT NULL DEFAULT '',
    geo_region           TEXT NOT NULL DEFAULT '',
    geo_asn              TEXT NOT NULL DEFAULT '',
    geo_updated_at       TIMESTAMPTZ,
    custom_region        TEXT NOT NULL DEFAULT '',

    -- 跨重启持久化流量账本
    last_boot_id         TEXT NOT NULL DEFAULT '',
    last_boot_rx_bytes   BIGINT NOT NULL DEFAULT 0 CHECK (last_boot_rx_bytes >= 0),
    last_boot_tx_bytes   BIGINT NOT NULL DEFAULT 0 CHECK (last_boot_tx_bytes >= 0),
    total_rx_bytes       BIGINT NOT NULL DEFAULT 0 CHECK (total_rx_bytes >= 0),
    total_tx_bytes       BIGINT NOT NULL DEFAULT 0 CHECK (total_tx_bytes >= 0),
    traffic_reset_at     TIMESTAMPTZ,

    -- 传感器能力标记（用于在离线或首屏加载时判断是否展示温度/功率图表）
    has_temp_sensor      BOOLEAN NOT NULL DEFAULT FALSE,
    has_power_sensor     BOOLEAN NOT NULL DEFAULT FALSE,

    last_seen_at         TIMESTAMPTZ,
    created_at           TIMESTAMPTZ NOT NULL DEFAULT NOW(),
    updated_at           TIMESTAMPTZ NOT NULL DEFAULT NOW(),

    PRIMARY KEY (user_id, node_id)
);

CREATE INDEX IF NOT EXISTS idx_probe_nodes_user_sort
    ON probe_nodes(user_id, sort_order ASC, created_at ASC);
```

- **`physical_disks` JSONB 元素结构**：
  ```json
  [
    {
      "device": "nvme0n1",
      "model": "Fanxiang S500Pro 1TB",
      "kind": "nvme",
      "physical_bytes": 1024209543168,
      "fs_total_bytes": 1023100000000,
      "fs_used_bytes": 335000000000,
      "temp_c": 41.0
    }
  ]
  ```
  其中 `kind` 枚举值为 `"nvme" | "ssd" | "hdd" | "virtio" | "other"`；未挂载文件系统的裸盘 `fs_total_bytes` 与 `fs_used_bytes` 为 `0`；无硬盘温度传感器时 `temp_c` 为 `null`。

### 2. `probe_metric_samples`（分钟级时序采样表，滚动保留 30 天）

采用按节点×分钟收敛的单行宽表结构（单节点每日最多 `1,440` 行），固定列存核心指标，可空 `sensors` 存多探头细分读数：

```sql
CREATE TABLE IF NOT EXISTS probe_metric_samples (
    user_id             BIGINT NOT NULL,
    node_id             TEXT NOT NULL,
    bucket_at           TIMESTAMPTZ NOT NULL, -- UTC 分钟整点 date_trunc('minute', ts)
    sample_count        SMALLINT NOT NULL DEFAULT 1 CHECK (sample_count > 0),

    -- CPU 与系统负载
    cpu_pct_avg         REAL NOT NULL CHECK (cpu_pct_avg >= 0),
    cpu_pct_max         REAL NOT NULL CHECK (cpu_pct_max >= 0),
    load_1              REAL NOT NULL CHECK (load_1 >= 0),
    load_5              REAL NOT NULL CHECK (load_5 >= 0),
    load_15             REAL NOT NULL CHECK (load_15 >= 0),

    -- 物理内存（无 Swap）与去重后的物理磁盘总用量
    mem_used_bytes      BIGINT NOT NULL CHECK (mem_used_bytes >= 0),
    mem_total_bytes     BIGINT NOT NULL CHECK (mem_total_bytes >= 0),
    disk_used_bytes     BIGINT NOT NULL CHECK (disk_used_bytes >= 0),
    disk_total_bytes    BIGINT NOT NULL CHECK (disk_total_bytes >= 0),

    -- 网络上下行速率 (Bytes/s) 与该分钟消耗流量增量 (Bytes)
    net_rx_bps_avg      BIGINT NOT NULL CHECK (net_rx_bps_avg >= 0),
    net_rx_bps_max      BIGINT NOT NULL CHECK (net_rx_bps_max >= 0),
    net_tx_bps_avg      BIGINT NOT NULL CHECK (net_tx_bps_avg >= 0),
    net_tx_bps_max      BIGINT NOT NULL CHECK (net_tx_bps_max >= 0),
    net_rx_bytes_delta  BIGINT NOT NULL DEFAULT 0 CHECK (net_rx_bytes_delta >= 0),
    net_tx_bytes_delta  BIGINT NOT NULL DEFAULT 0 CHECK (net_tx_bytes_delta >= 0),

    -- 硬件温度 (°C) 与功率 (W)：无传感器时为 NULL
    temp_c_avg          REAL,
    temp_c_max          REAL,
    power_w_avg         REAL,
    power_w_max         REAL,
    sensors             JSONB, -- 例: {"temps":{"cpu_pkg":48.2,"nvme0n1":41.0},"powers":{"cpu_rapl":21.5,"amdgpu":11.0}}

    PRIMARY KEY (user_id, node_id, bucket_at),
    FOREIGN KEY (user_id, node_id) REFERENCES probe_nodes(user_id, node_id) ON DELETE CASCADE
);

CREATE INDEX IF NOT EXISTS idx_probe_metric_samples_bucket
    ON probe_metric_samples(bucket_at);
```

### 3. `probe_metric_hourly`（小时级永久归档表，永不过期）

单节点每年仅 `8,760` 行，支撑 >30 天长跨度折线图以及按小时/按日/按月的历史流量消耗聚合：

```sql
CREATE TABLE IF NOT EXISTS probe_metric_hourly (
    user_id             BIGINT NOT NULL,
    node_id             TEXT NOT NULL,
    bucket_at           TIMESTAMPTZ NOT NULL, -- UTC 小时整点 date_trunc('hour', ts)
    sample_count        INT NOT NULL DEFAULT 1 CHECK (sample_count > 0),

    -- CPU 与系统负载
    cpu_pct_avg         REAL NOT NULL CHECK (cpu_pct_avg >= 0),
    cpu_pct_max         REAL NOT NULL CHECK (cpu_pct_max >= 0),
    load_1_avg          REAL NOT NULL CHECK (load_1_avg >= 0),
    load_1_max          REAL NOT NULL CHECK (load_1_max >= 0),
    load_5_avg          REAL NOT NULL CHECK (load_5_avg >= 0),
    load_15_avg         REAL NOT NULL CHECK (load_15_avg >= 0),

    -- 物理内存与物理磁盘总用量
    mem_used_avg        BIGINT NOT NULL CHECK (mem_used_avg >= 0),
    mem_used_max        BIGINT NOT NULL CHECK (mem_used_max >= 0),
    mem_total_bytes     BIGINT NOT NULL CHECK (mem_total_bytes >= 0),
    disk_used_avg       BIGINT NOT NULL CHECK (disk_used_avg >= 0),
    disk_used_max       BIGINT NOT NULL CHECK (disk_used_max >= 0),
    disk_total_bytes    BIGINT NOT NULL CHECK (disk_total_bytes >= 0),

    -- 网络上下行速率 (Bytes/s) 与该小时精确流量增量 (Bytes)
    net_rx_bps_avg      BIGINT NOT NULL CHECK (net_rx_bps_avg >= 0),
    net_rx_bps_max      BIGINT NOT NULL CHECK (net_rx_bps_max >= 0),
    net_tx_bps_avg      BIGINT NOT NULL CHECK (net_tx_bps_avg >= 0),
    net_tx_bps_max      BIGINT NOT NULL CHECK (net_tx_bps_max >= 0),
    net_rx_bytes_delta  BIGINT NOT NULL DEFAULT 0 CHECK (net_rx_bytes_delta >= 0),
    net_tx_bytes_delta  BIGINT NOT NULL DEFAULT 0 CHECK (net_tx_bytes_delta >= 0),

    -- 硬件温度 (°C) 与功率 (W)：无传感器时为 NULL
    temp_c_avg          REAL,
    temp_c_max          REAL,
    power_w_avg         REAL,
    power_w_max         REAL,
    sensors             JSONB,

    PRIMARY KEY (user_id, node_id, bucket_at),
    FOREIGN KEY (user_id, node_id) REFERENCES probe_nodes(user_id, node_id) ON DELETE CASCADE
);
```

---

## 三、后端权限声明与 HTTP / SSE 接口契约（`/api/v1/probe/*`）

模块 ID：`probe`，路由前缀：`/api/v1/probe`。所有对外请求与响应结构统一定义在 `backend/internal/modules/probe/dto.go`，经 `make gen`（`sqlc` + `tygo`）同步至前端 `api.gen.ts`。

### 1. API Key 细粒度权限声明（`RegisterPermissions`）

| 权限标识 (`Key`) | `ResourceType` | `AllowQueryKey` | 权限说明 |
| :--- | :---: | :---: | :--- |
| `probe:report` | `"probe_node"` | `false` | 允许探针调用 `POST /nodes/{node_id}/report` 单向上报数据；通过 `ResourceLister` 列出用户已有节点，支持签发单节点最小权限 Key 或 `["*"]` 通配自动注册 Key |
| `probe:read` | `""` | `false` | 允许调用只读查询接口（节点列表快照、单节点详情脱敏视图、历史时序曲线）；不允许管理节点、校准流量或查看明文公网 IP |

### 2. 接口总览

| 方法与路径 | 允许鉴权 | API Key 权限 | 说明 |
| :--- | :--- | :--- | :--- |
| `POST /api/v1/probe/report` | Bearer | `probe:report` | 单节点专属 Key 自动推导 `node_id` 的极简上报入口（无需传 `-n`） |
| `POST /api/v1/probe/nodes/{node_id}/report` | Cookie / Bearer | `probe:report`（校验 `{node_id}`） | 显式指定节点 ID 的探针单向状态上报（适配通配 `*` Key 或多节点 Key） |
| `GET /api/v1/probe/install.sh` | Cookie / Bearer | `probe:report` | 返回内嵌的一键安装脚本（由被控机通过 `curl -H "Authorization: Bearer ydk_..."` 直接拉取执行，复用原有鉴权路由，不开放匿名端点） |
| `GET /api/v1/probe/nodes` | Cookie / Bearer | `probe:read` | 获取机群汇总统计与全部节点最新状态快照（公网 IP 脱敏） |
| `GET /api/v1/probe/stream` | 仅 OIDC Cookie | — | SSE 实时事件流：首帧推送 `snapshot`，后续按 2 秒节流合并推送 `tick` 增量与节点变更事件 |
| `POST /api/v1/probe/nodes` | 仅 OIDC Cookie | — | 预创建节点（服务端自动生成唯一 `node_id`，用于签发单节点限定权限 API Key 时按 `node_id` 反向显示节点名称） |
| `GET /api/v1/probe/nodes/{node_id}` | Cookie / Bearer | `probe:read` | 获取单节点完整硬件档案、物理硬盘明细、传感器最新读数与流量账本；仅 OIDC Cookie 允许传 `?reveal_ip=true` 返回明文 IP |
| `PATCH /api/v1/probe/nodes/{node_id}` | 仅 OIDC Cookie | — | 修改节点名称 `name`、排序权重 `sort_order`、自定义地区覆盖 `custom_region` |
| `POST /api/v1/probe/nodes/{node_id}/traffic` | 仅 OIDC Cookie | — | 清零或手动校准该节点累计上下行流量基数 |
| `POST /api/v1/probe/nodes/reorder` | 仅 OIDC Cookie | — | 提交有序 `node_ids` 批量更新卡片排序 |
| `DELETE /api/v1/probe/nodes/{node_id}` | 仅 OIDC Cookie | — | 删除节点并级联清理其全部内存态与历史时序数据 |
| `GET /api/v1/probe/nodes/{node_id}/history` | Cookie / Bearer | `probe:read` | 查询单节点历史折线图与时段流量统计数据（自动衔接内存秒级缓冲、30 天分钟表与永久小时归档表） |

---

### 3. 核心接口请求与响应协议明细

#### (1) 探针心跳上报：`POST /api/v1/probe/nodes/{node_id}/report`

- **鉴权与自动注册规则**：
  - 使用 `auth.RequirePermission("probe:report", auth.ParamResource("node_id"))`；
  - `node_id` 必须匹配 `^[a-zA-Z0-9][a-zA-Z0-9._-]{0,63}$`，否则返回 `400 bad_request`；
  - 若节点尚未存在于 `probe_nodes`：当调用方为 OIDC 会话或持有 `resources: ["*"]` 策略的 API Key 时自动创建节点（初始 `name` 取 `system.hostname`，为空则取 `node_id`）；单个用户节点总数设置服务端安全护栏（默认上限 `200` 个节点，防止异常脚本随机生成 `node_id` 刷爆内存）。
- **请求体（`ReportRequest`）**：
  - `system` 与 `endpoints` 支持按需携带（探针启动首包及发生变更或每 60 秒携带，省略时服务端沿用已落库值）；`sensors` 在无对应硬件探头的机器上可省略。
  ```json
  {
    "agent_version": "0.1.0",
    "uptime_seconds": 864120,
    "system": {
      "hostname": "hk-bgp-01",
      "os_distro": "Debian GNU/Linux 12",
      "kernel_version": "6.1.0-28-amd64",
      "arch": "x86_64",
      "cpu_model": "AMD EPYC 7B12",
      "cpu_cores": 2,
      "mem_total_bytes": 2097152000
    },
    "endpoints": {
      "public_ipv4": "203.0.113.10",
      "public_ipv6": "2400:8902::f03c:93ff:fe12:3456"
    },
    "cpu": {
      "usage_pct": 14.6,
      "load_1": 0.24,
      "load_5": 0.18,
      "load_15": 0.12
    },
    "memory": {
      "total_bytes": 2097152000,
      "used_bytes": 642818048
    },
    "disk": {
      "total_bytes": 1023100000000,
      "used_bytes": 335000000000,
      "physical_disks": [
        {
          "device": "nvme0n1",
          "model": "Fanxiang S500Pro 1TB",
          "kind": "nvme",
          "physical_bytes": 1024209543168,
          "fs_total_bytes": 1023100000000,
          "fs_used_bytes": 335000000000,
          "temp_c": 41.0
        }
      ]
    },
    "network": {
      "boot_id": "7f9c2d1e-4b3a-4c8e-9a1b-2d3e4f5a6b7c",
      "boot_rx_bytes": 18492019302,
      "boot_tx_bytes": 9382716450,
      "rx_bps": 128450,
      "tx_bps": 45210
    },
    "sensors": {
      "cpu_temp_c": 48.5,
      "power_total_w": 32.4,
      "temps": [
        { "key": "cpu_pkg", "label": "CPU Package", "value": 48.5 },
        { "key": "nvme0n1", "label": "NVMe 0", "value": 41.0 }
      ],
      "powers": [
        { "key": "cpu_rapl", "label": "CPU Package", "value": 21.2 },
        { "key": "amdgpu", "label": "AMD GPU", "value": 11.2 }
      ]
    }
  }
  ```
- **响应体（`200 OK`）**：极简确认包，保持单向无控制语义：
  ```json
  {
    "ok": true,
    "server_time": "2026-12-25T00:00:00Z"
  }
  ```

#### (2) 机群列表快照与 SSE 实时流：`GET /api/v1/probe/nodes` & `GET /api/v1/probe/stream`

- **`GET /api/v1/probe/nodes` 响应体（`NodesListResponse`）**：
  ```json
  {
    "summary": {
      "total_nodes": 3,
      "online_nodes": 2,
      "rx_bps_total": 1548200,
      "tx_bps_total": 324100,
      "total_rx_bytes": 549755813888,
      "total_tx_bytes": 192414534860
    },
    "nodes": [
      {
        "node_id": "hk-bgp-01",
        "name": "香港主力机",
        "sort_order": 0,
        "online": true,
        "last_seen_at": "2026-12-25T00:00:00Z",
        "uptime_seconds": 864120,
        "system": {
          "hostname": "hk-bgp-01",
          "os_distro": "Debian GNU/Linux 12",
          "kernel_version": "6.1.0-28-amd64",
          "arch": "x86_64",
          "cpu_model": "AMD EPYC 7B12",
          "cpu_cores": 2,
          "mem_total_bytes": 2097152000,
          "disk_total_bytes": 1023100000000,
          "physical_disk_count": 1
        },
        "location": {
          "region": "中国香港",
          "asn": "AS13335 Cloudflare, Inc.",
          "is_custom": false,
          "is_lan": false,
          "has_ipv4": true,
          "has_ipv6": true,
          "ipv4_masked": "203.0.*.*",
          "ipv6_masked": "2400:8902::*"
        },
        "stats": {
          "cpu_usage_pct": 14.6,
          "load_1": 0.24,
          "load_5": 0.18,
          "load_15": 0.12,
          "mem_used_bytes": 642818048,
          "mem_total_bytes": 2097152000,
          "disk_used_bytes": 335000000000,
          "disk_total_bytes": 1023100000000,
          "rx_bps": 128450,
          "tx_bps": 45210,
          "total_rx_bytes": 128492019302,
          "total_tx_bytes": 49382716450,
          "traffic_reset_at": null,
          "cpu_temp_c": 48.5,
          "power_total_w": 32.4
        },
        "capabilities": {
          "has_temp_sensor": true,
          "has_power_sensor": true
        }
      }
    ]
  }
  ```
- **`GET /api/v1/probe/stream`（SSE）规范**：
  - 响应头设置 `Content-Type: text/event-stream; charset=utf-8`、`Cache-Control: no-cache, no-store, must-revalidate`、`X-Accel-Buffering: no`；每 25 秒发 `: ping` 保活；单用户上限 **16** 条并发 SSE 连接（超出淘汰最旧连接）；
  - 事件名统一为 `event: probe`，`data` JSON 包含 `type` 字段：
    - `"snapshot"`：连接建立后立即下发一次完整的 `NodesListResponse`；
    - `"tick"`：仅当该用户存在活跃 SSE 订阅者时，按 **2 秒节流周期**合并推送最新 `summary` 与发生状态/数值更新的节点数组（无活跃订阅者时不启动定时器）；
    - `"node_upserted"` / `"node_deleted"` / `"nodes_reordered"`：管理操作触发时即时广播。

#### (3) 单节点详情与管理接口

- **`GET /api/v1/probe/nodes/{node_id}?reveal_ip=true|false`**：
  - 返回上述节点结构的基础上，补充完整 `physical_disks` 数组、最新传感器全量明细 `sensors`（`temps`、`powers`）、`agent_version`、自动解析地区 `geo_region` 与手动覆盖 `custom_region`；
  - 默认 `reveal_ip=false` 时 `public_ipv4` 与 `public_ipv6` 字段为空/省略；传 `reveal_ip=true` 时校验 `auth.PrincipalSession`（若为 API Key 返回 `403 forbidden`），校验通过后填充明文 `public_ipv4` 与 `public_ipv6`。
- **`POST /api/v1/probe/nodes`（预创建节点）**：
  - 请求：`{ "name": "家里 NAS", "custom_region": "局域网" }`（仅 `name` 必填，服务端自动生成唯一 `node_id` 如 `nd_a1b2c3d4e5`，并在创建/查看 API Key 时由 `ResourceLister` 自动根据 `node_id` 反向展示节点名称）；
  - 成功返回 `201 Created`。
- **`PATCH /api/v1/probe/nodes/{node_id}`（更新节点设置）**：
  - 请求（指针可选字段，仅更新传入项）：`{ "name": "东京轻量", "sort_order": 1, "custom_region": "日本 · 东京" }`（`custom_region` 传 `""` 即清除手动覆盖、恢复自动 GeoIP）。
- **`POST /api/v1/probe/nodes/{node_id}/traffic`（流量清零 / 校准基数）**：
  - 请求：`{ "total_rx_bytes": 0, "total_tx_bytes": 0 }`（清零传 `0`，校准传目标非负字节数）；
  - 同步更新内存账本与 `probe_nodes` 表（置 `traffic_reset_at = NOW()`，不改动 `last_boot_id` 与 `last_boot_rx/tx_bytes`），立即广播 SSE 更新。
- **`POST /api/v1/probe/nodes/reorder`**：
  - 请求：`{ "node_ids": ["hk-bgp-01", "jp-tyo-02", "nas-home"] }`。
- **`DELETE /api/v1/probe/nodes/{node_id}`**：
  - 同步移除内存实时状态/环形缓冲并删除 `probe_nodes` 行（数据库外键 `ON DELETE CASCADE` 自动清理分钟表与小时表），返回 `{ "ok": true }`。

#### (4) 历史折线图与流量趋势查询：`GET /api/v1/probe/nodes/{node_id}/history`

- **查询参数**：
  - `range`（可选预设窗口）：`1h` | `6h` | `24h` | `7d` | `30d` | `90d` | `1y` | `all`（默认 `24h`）；
  - `start`、`end`（可选 RFC3339 时间戳；传入时覆盖 `range`）；
  - `granularity`（可选聚合粒度）：`auto`（默认）| `raw`（秒级内存缓冲）| `minute` | `15m` | `hour` | `day`；
  - `tz`（可选 IANA 时区，用于 `granularity=day` 按自然日聚合流量柱状图时对齐零点；未传时默认取平台 `auth.UserTimezone(ctx)`）。
- **`granularity=auto` 自动路由策略**：
  - 窗口 `<= 1h`：优先读取 **Tier 0 内存秒级环形缓冲**（若服务端刚重启导致内存不足 1 小时，早于内存最早点的时间段自动用 `probe_metric_samples` 分钟点无缝拼接），输出粒度 `"raw"`；
  - 窗口 `<= 24h`：查 `probe_metric_samples`，输出粒度 `"minute"`（最多 1,440 点）；
  - 窗口 `<= 7d`：查 `probe_metric_samples` 按 15 分钟桶聚合，输出粒度 `"15m"`（最多 672 点）；
  - 窗口 `<= 90d`：查 `probe_metric_hourly`（当前未结束小时拼接 `probe_metric_samples`），输出粒度 `"hour"`（最多 2,160 点）；
  - 窗口 `> 90d`：查 `probe_metric_hourly` 按用户时区自然日聚合，输出粒度 `"day"`。
- **响应体（`NodeHistoryResponse`）**：
  ```json
  {
    "node_id": "hk-bgp-01",
    "start": "2026-12-24T00:00:00Z",
    "end": "2026-12-25T00:00:00Z",
    "granularity": "minute",
    "timezone": "Asia/Shanghai",
    "totals": {
      "rx_bytes_delta": 3241982100,
      "tx_bytes_delta": 918273100
    },
    "sensor_keys": {
      "temps": ["cpu_pkg", "nvme0n1"],
      "powers": ["cpu_rapl", "amdgpu"]
    },
    "points": [
      {
        "ts": "2026-12-24T00:00:00Z",
        "cpu_pct_avg": 12.4,
        "cpu_pct_max": 28.1,
        "load_1": 0.21,
        "load_5": 0.19,
        "load_15": 0.15,
        "mem_used_bytes": 642818048,
        "mem_total_bytes": 2097152000,
        "disk_used_bytes": 335000000000,
        "disk_total_bytes": 1023100000000,
        "net_rx_bps_avg": 115200,
        "net_rx_bps_max": 482000,
        "net_tx_bps_avg": 38400,
        "net_tx_bps_max": 129000,
        "net_rx_bytes_delta": 6912000,
        "net_tx_bytes_delta": 2304000,
        "temp_c_avg": 47.8,
        "temp_c_max": 51.0,
        "power_w_avg": 31.5,
        "power_w_max": 38.2,
        "temps": { "cpu_pkg": 47.8, "nvme0n1": 41.0 },
        "powers": { "cpu_rapl": 20.5, "amdgpu": 11.0 }
      }
    ]
  }
  ```

---

## 四、服务端安全护栏汇总

| 护栏项 | 限制策略 | 目的 |
| :--- | :--- | :--- |
| **上报请求体上限** | 压缩前/解压后均限制 `<= 64 KiB`（`io.LimitReader` 防 Gzip 炸弹） | 防止恶意超大报文消耗服务端内存 |
| **单用户最大节点数** | 默认上限 `200` 个节点 | 防止持有 `["*"]` 权限的泄露 Key 随机伪造 `node_id` 撑爆内存与表行数 |
| **单节点传感器子项上限** | `physical_disks <= 32` 块、`temps <= 32` 项、`powers <= 16` 项，字符串字段长度裁剪校验 | 限制 `JSONB` 单行体积膨胀 |
| **内存环形缓冲容量** | 每活跃节点固定上限 `1,200` 个点（按 3s 约 1 小时，单节点约 `80 KiB`）；超过 2 小时未上报的离线节点自动释放内存环形缓冲 | 保证常驻内存可控、离线退役节点零内存泄漏 |
| **GeoIP 出站防护** | 仅在公网 IP 首次出现或变更时触发，强制走 `httpx.NewSafeHTTPClient(5s)` + 响应上限 `64 KiB` + 失败退避冷却 `30m` | 防 SSRF / DNS Rebinding，且在外部 GeoIP 源抖动时不重复请求 |
| **SSE 并发连接上限** | 每 `user_id` 最多 `16` 条并发 SSE 连接，按 2 秒节流合并推送 | 保护服务端文件描述符与前端渲染开销 |
