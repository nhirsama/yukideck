# YukiDeck 文档目录

- [总体架构与平台底座设计](./architecture.md)：分层架构、双部署模式、模块插件契约、OIDC 与全局 API Key、消息中枢与自定义推送终结点。
- [新增模块接入指南（Checklist）](./module-guide.md)：前后端垂直切片改动清单、`sqlc` 迁移、`tygo` 类型同步与自检项。
- [日程与提醒模块（`planner`）设计方案](./planner-module.md)：统一事项模型、日历/农历/DST 算法、部分索引与事件驱动调度。
- [AI Agent 用量统计模块（`ai-usage`）设计方案](./ai-usage-module.md)：小时×会话 UUID 模型、多维统计 API、服务端定价与 `collector/` 同步工具。
- [个人物品与资产管理模块（`assets`）详细设计方案](./assets-module.md)：多币种实时汇率换算、两级分类与预置分类、统一实体子物品归属、财务口径与三视图工作区。
- [剪切板模块（`clipboard`）详细设计方案](./clipboard-module.md)：纯文本云剪切板、可配置体积护栏、CodeMirror 6 编辑与 Markdown 预览、SSE 近似实时同步，以及独立的端到端加密末影箱。
- [使用时间模块（`screen-time`）详细设计方案](./screen-time-module.md)：零侵入定时拉取 WakaTime `/summaries` 与 `/durations` 永久归档、多维统计、年度热力图与每日编码时间轴。
- [米家数据看板模块（`mijia`）详细设计方案](./mijia-module.md)：单账号纯只读 Passport 扫码登录与无感续签、不限年限全量历史回填、近 30 天原始点 + 永久小时级 P95/均值/极值归档及 Recharts 可视化。
- [服务器探针模块（`probe`）后端接口与数据库设计方案](./probe-module.md)：无状态单向状态上报、服务端 `boot_id` 跨重启流量账本、低频双栈 IP 与 GeoIP 变更缓存、内存/分钟/小时三级时序表结构及 REST/SSE 接口契约。
- [阶段实施与验证记录](./walkthrough.md)：已完成各阶段的交付清单与测试验证结果。
