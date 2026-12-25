# 常见问题与结论（FAQ）

---

## Q1. DeepSeek fetch 是服务端执行还是本地执行？

**结论：由 DeepSeek 服务端执行，不会回调调用方本地。**

- 本地只发一次 HTTPS 请求到 `api.deepseek.com/anthropic/v1/messages`；
- 模型在服务端决定调用 `deepseek_read_url` / `deepseek_web_search`，由 DeepSeek 服务端抓取器直接出网 GET 目标；
- 实测抓取器身份：UA `Mozilla/5.0 (X11; Linux x86_64; rv:162.0) Gecko/20100101 Firefox/162.0`，来源为 CN 地区云服务商出口，与调用方出口不同；
- 本地网络受限不影响抓取（只要 implant 能访问 `api.deepseek.com`）；
- 抓取过程无任何向本地的回连；本地只收到 SSE 响应体。

---

## Q2. 为什么 implant 要带 `--server`？不能全部走 DeepSeek chat 的 fetch 吗？

**结论：`--server` 不是 implant 直连的地址，而是让 DeepSeek 抓取器去 GET 的 URL。teamserver 是必须的“外部信箱”，但可以换成 Serverless/固定域名。**

原因：

1. fetch 由 DeepSeek 服务端发起，只能访问公网 URL；implant 在内网/NAT 后，DeepSeek 无法反向访问它；
2. chat API 无共享状态：操作者和 implant 是两次独立请求，模型无法在中间记住/转发消息；
3. server tool 只有读能力（search/read_url），不能写入、不能回调，也没有给“操作端”提交命令的入口；
4. 因此必须有外部可写可读的 HTTP 状态端点保存任务和回收结果 —— 即 teamserver。

`implant` 全程只连 `api.deepseek.com`；`--server` 只是拼进提示词 URL 的字符串。操作端 `tsctl` 直接连 teamserver `/op/*` 写任务、读结果，这部分不经过 DeepSeek。

第三方死信箱（paste/Gist/ntfy）只是把 teamserver 换成第三方服务，仍然需要地址，且通常不支持 GET 写入、可靠性有限、会留下第三方日志。

---

## Q3. 现在是不是模型在处理返回数据？server tool 会返回响应正文吗？

**结论：正文不会直接返回给客户端；当前上下行数据都由模型“原样转述”一次（只是抄 base64，不做语义处理）。**

一次请求里 SSE 返回的三类信息：

| 信息 | 是否明文到达客户端 | 说明 |
|---|---|---|
| `server_tool_use` 的 input（模型生成的 URL） | 是 | 上行 URL 本身就是模型生成的 tool 入参（原样抄提示词中的 URL） |
| `web_fetch_tool_result` 的 `url/title/published_at/kind/error_code/signature` | 是 | 元数据；正文**不在其中**，`document.source.data` 恒为 `""`，加密正文在 `signature`，客户端解不开 |
| 模型 text 输出 | 是 | 模型看见了正文（服务端已注入上下文），按提示词把 `BEGIN:..:END` 中的 base64 原样放入代码块 |

因此：
- 上行结果数据到达 teamserver 的是原始 query 字节（逐字节还原），但 URL 由模型生成，存在拒答/截断风险；
- 下行任务必须经模型 text 转述，客户端本地解码/校验后执行；
- 模型看到的是 base64 密文而非命令明文；执行与结果处理都在 implant 本地完成；
- 若想完全不过模型拿原文：只有独立 API `POST /v1/tools/fetch` 会返回原始 `{"title","content"}`；chat server tool 路径没有该能力（`title` 等元数据长度/抽取不可控，不适合当通道）。

---

## Q4. “非 200 状态码就不收费”这个思路成立吗？为什么用 201？

**结论：该说法只对独立 Fetch API 成立；走 chat 服务端工具时工具本身不计费，只按模型 token 计费。换 201 不能省 token 费用，但 201 仍是有意义的选择。**

官方文档与实测：

- 独立 `Fetch API`（`POST /v1/tools/fetch`）：5 元 / 1000 次**成功请求**；只有返回 HTTP 200 且拿到正文才计费，失败不计费；
- 自 2026-11-18 起，调用模型触发的服务端搜索/抓取**工具调用本身不计费**，结果拼进上下文按模型 token 计费；
- 实测 `usage.server_tool_use.web_fetch_requests` 无论 200 还是 404 都计 1；201 时 `tool_fetch=1` 与 200 相同；
- 但抓取器行为决定了状态码选择：
  - **4xx/5xx：正文不会送入模型**，模型只看到“returns a status code: 404/500”，拿不到响应头/正文；
  - **2xx 的非 200（201/202/206/299）：正文照常交付模型**；
  - 所以用 **201**：既保证正文可读，又不在语义上表示 200 成功抓取（对按成功计费的独立抓取体系也友好）。

真正省钱手段是减少模型 token：显式关闭 thinking、只声明 `deepseek_read_url`、结果 zlib 压缩减少请求次数、空闲轮询间隔放宽。

> 若环境允许直接调用独立 Fetch API，可以构建近乎零成本的 C2：teamserver 对上传/轮询回 404（Fetch API 失败不计费，数据已随 GET query 到达），只有下发任务时回 200 + 正文（每次 0.005 元）。详见 [fetch-vs-chat.md](fetch-vs-chat.md)。

---

## Q5. 为什么只能用 GET？数据不能走 header 吗？

**结论：抓取器只发 GET，且响应头对模型/客户端不可见。**

- 服务端工具 `deepseek_read_url` 的入参只有 URL，底层抓取请求固定 GET；对只接受 POST 的地址会得到 405（并且 4xx 正文不可见）；
- 实测 `/hdr/X-C2-Task/xxx` 返回自定义响应头时，模型只收到正文 `OK-HDR-BODY`，完全看不到 `X-C2-*` 头；
- 上行数据放 GET query（base64url 安全字符，无需二次转义膨胀）；下行数据放 201 响应正文，由模型转述；
- 会跟随 302 重定向（跳到的新地址正文可正常获取）。

---

## Q6. 性能受哪些因素影响？

**结论：主要影响因素为 thinking、抓取链路的 10s 长尾、分片方式与 URL 长度。**

已采用的机制（详见 [performance.md](performance.md)）：

1. 显式 `thinking:{"type":"disabled"}`：默认开启 thinking，实测单次多 1–5s、多耗 75–360 thinking tokens；关闭后 0.6–1.4s、out≈7 tokens；
2. 分片并发 `--parallel 3`：4 分片输出从串行 ~15s 降到 ~4.8s 批；
3. 输出 zlib 压缩（`z=1`）：1.1KB 文本压到 548B，分片 4→2；
4. 有活不 sleep：仅全空闲时按 `--interval`（默认 2s）等待；
5. 缩短 URL：cid 缩短为 8 字符、去多余时间戳参数、分片 450 字符（实测 URL≤560 可靠上限）；
6. tsctl 轮询 0.5s。

链路因素：临时隧道公网链路偶发 ~10.0s fetch 耗时（约 30–50% 请求；同一抓取器访问 `example.com` 稳定 0.3–0.8s），公网直连部署时抓取延迟通常为 0.1–0.5s。

---

## Q7. 模型会不会改写/拒答/截断？现有可靠性机制是什么？

**结论：存在概率；协议按不可信信道处理，使用 base64 + 校验 + 幂等重试 + 去重。**

- 实测 base64 原样复制在 88/344/1368/2732 字符上 100% 精确（多轮实测）；
- 风险点：
  - 模型偶发拒答“我没有联网能力”→ 不调工具（换提示词重试，3 套提示词 + worker 内重试 3 次）；
  - URL 过长（>~1000 字符）模型会把 tool 入参 URL 截断成 497 字符 → 分片上限 450、URL≤~560；
  - 单消息多 URL 会被改写/截断 → 严格 1 URL/请求；
  - 模型只回半截代码块 → 解析兜底（未闭合栅栏/裸 `BEGIN:..:END`）；解析失败任务靠超时重投；
- 校验与幂等：
  - 任务 JSON 带 beacon seq `s`，不匹配丢弃；
  - 分片在确认抓取到达 teamserver 后才消费，失败下轮重发，同 `rid/c` 覆盖幂等；
  - 同一 task 重投由本地 `History[task_id]` 去重，只重发结果不重复执行；
  - 超时 `--timeout 300s` 自动重投；
- 当前链路未启用端到端加密，依赖 base64 + JSON + seq 校验。

---

## Q8. 单次能传多大？容量与吞吐是多少？

- 上行单分片：450 字符 base64url ≈ **337 字节原始数据**（压缩后实际能传更多文本，zlib 常见 2–10 倍）；
- 单请求 URL 上限：可靠 ≤ ~560 字符；分片 URL 带满 450 数据时 ~566；
- 下行单任务：201 正文经模型转述，实测 2732 字符 base64（2KB 原始）逐字节精确；再大受 `max_tokens=2048` 限制会被截断；
- 并发默认 3 片同时传；大输出总耗时 ≈ ceil(分片数/3) 个请求周期；
- 长输出（如 1.1KB 文本）压缩后 548B → 2 片 → 单周期（无网络卡顿）完成；
- 多 session：每台主机独立 cid；teamserver 按 cid 隔离任务与结果。

---

## Q9. 为什么 implant 不直接连 teamserver？teamserver 暴露公网安全吗？

- implant 只连 DeepSeek，不直连 teamserver；目标侧看到的是 DeepSeek 抓取器出口，而不是 implant 所在网络；
- 当前 `/op/*` 管理接口无鉴权，任何能访问 teamserver 地址的请求都可读取 session、投递任务、查看结果；
- `/c2` 接口无额外校验参数，只依赖 URL 不可预测性；
- implant 持有 DeepSeek API Key；所有流量经第三方模型服务，可能被内容审核或记录。

---

## Q10. 为什么 `tsctl --exec` 有时要 10–20 秒？

链路包含两个方向各一次模型调用，且每次调用都可能踩中隧道长尾：

```
tsctl queued ──等待下一个空闲轮询 beacon──> teamserver 下发 ──模型复述──> implant 执行
   └─ 等待上传轮询(有活不 sleep) ──分片(压缩+并发)──> teamserver 标记 done ──tsctl 0.5s 轮询看到
```

- 无卡顿样本：小命令 7.5s 左右端到端（含排队等待 2s 间隔、两次模型调用各 0.6–1.4s、轮询粒度）；
- 踩中 临时隧道 10s fetch 长尾：每次 +10s，出现 10–21s 很常见；
- 影响延迟的配置：`--interval`（空闲轮询间隔）、`--parallel`（分片并发数）与 teamserver 部署链路。
