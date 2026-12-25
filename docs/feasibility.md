# 协议能力与约束（实测）

以下结论通过可控 HTTP 探针与 DeepSeek 接口实测得到，与实现语言无关。

## 1. 抓取器行为

| 项目 | 实测 |
|---|---|
| 请求方法 | 仅 GET；对 `/post-only`（只收 POST）收到 405，且正文不可见 |
| User-Agent | `Mozilla/5.0 (X11; Linux x86_64; rv:162.0) Gecko/20100101 Firefox/162.0` |
| 出口位置 | 经隧道转发的来源头观测为 CN 地区云服务商出口，与调用方出口不同；证明抓取在 DeepSeek 服务端 |
| 重定向 | 302 自动跟随，最终页正文可拿到 |
| 响应头可见性 | 自定义响应头 `X-C2-Task` 模型完全看不到，只看到正文 `OK-HDR-BODY` |
| 请求头/参数 | 自定义 query 参数原样到达（`/echo?probe=1&d=...` 记录一致） |

## 2. 状态码矩阵（响应体能否进入模型上下文）

| 目标响应 | 模型可见 | `web_fetch_tool_result` |
|---|---|---|
| 200 | 正文可见 | `web_fetch_result`，`tool_fetch=1` |
| 201 / 202 / 206 / 299 | **正文可见**（实测 201 返回 `BODY-201-PZ9X` 原样拿到） | `web_fetch_result` |
| 204 | 空响应；测到 CDN 520 | `url_not_accessible` |
| 300 / 304 | 不可见 | `url_not_accessible` |
| 403 / 404 / 405 / 500 | **正文不可见**，模型只看到 “returns a status code: 403” 等 | `web_fetch_tool_result_error` |
| 连接被重置/拒绝（如坏端口） | 不可见 | `unavailable` / 抓取失败 |

结论：**必须 2xx**；选 201 既能保证正文送入模型，又避开 200 状态语义。

## 3. 返回内容结构（SSE）

```jsonc
// content_block_start: web_fetch_tool_result
{
  "type": "web_fetch_tool_result",
  "tool_use_id": "...",
  "content": {
    "type": "web_fetch_result",
    "url": "https://...",
    "content": {
      "type": "document",
      "source": {"type": "text", "media_type": "text/plain", "data": ""},  // 恒为空
      "title": "..."
    },
    "published_at": null
  },
  "kind": "read_link",
  "signature": "..."   // 正文加密后放这里，客户端无法解密，只能回传
}
```

- 正文不回传客户端；`data` 恒空；正文只进服务端模型上下文；
- 错误时：`content: {"type":"web_fetch_tool_result_error","error_code":"url_not_accessible"}`；
- 搜索工具（`deepseek_web_search`）会多出明文 `snippet` 列表，但仅在搜索场景、长度有限且不可控，不适合作为通道；
- `usage.server_tool_use`：`web_search_requests / web_fetch_requests / tool_search / tool_fetch / tool_image_search`；失败抓取也计入 `web_fetch_requests`，但 `tool_fetch` 只有成功时为 1。

## 4. URL 长度与模型复制可靠性

模型必须把 URL 作为 tool 入参原样生成，URL 越长越慢且易被截断：

| URL 总长 | 场景 | 结果 |
|---|---|---|
| ~75 字符 | 空 beacon | 稳定，单次 fetch 0.3–1.4s（关 thinking） |
| ~407–561 字符 | 带 1 个满片数据（raw 225/300/340B，关 thinking） | 3/3、3/3、3/3 逐字节精确 |
| ~505 字符 | 上行分片（thinking 默认） | 3/3 精确 |
| ~925–950 字符 | 上行分片 | 2/3（未调用那次是模型拒答；调用时精确） |
| ~1357–1399 字符 | 上行分片 | **0/3：模型把 tool 入参 URL 截断为 497 字符，数据损坏** |
| 单消息 4 个 URL（每个 ~336 字符） | 多 URL 批量 | 只打开 2 个，且 `d` 被截成 46/71 字符 → 不可用 |
| 单消息 3 个短 URL（~100B 数据） | 多 URL 批量 | 3 个都被打开（小 payload 可行但无保障） |

→ 工程选择：每片 450 字符 base64url、URL ≤ ~570、严格 1 URL/请求、并发多个请求替代多 URL 消息。

## 5. 下行（模型复述）精确率

让 teamserver 返回 `BEGIN:<base64>:END`，提示词要求原样放入代码块，去掉空白后逐字节对比：

| payload base64 长度 | 精确率 |
|---|---|
| 88 字符（64B） | 4/4 |
| 344 字符（256B） | 4/4 |
| 1368 字符（1KB） | 2/2 |
| 2732 字符（2KB） | 2/2 |

失败形态：
- 模型拒答“我当前环境未提供 deepseek_read_url 工具”（不调工具）；
- 返回半截代码块 ` ``` `（空任务时偶发）；
- 大页（8000/32000 字节）会被 `max_tokens` 截断或模型自行总结，不能整页搬运。
→ 因此用 base64 + 代码块提示 + 兜底解析；任务包控制在 ≤2KB base64；命令本身很短，足够。

## 6. 计费规则（官方文档 + usage 实测）

- 价格页/指南原文要点：
  - 独立 Search API / Fetch API：每 1000 次**成功请求** 5 元；**独立请求只有返回 HTTP 200 且产生结果才计费**，失败/超时/无结果不计费；
  - 自北京时间 2026-11-18 12:00 起，调用模型触发的服务端搜索/网页抓取，**工具调用本身不再计费**，结果拼入上下文按模型 Token 用量计费；
- 实测 404/405/500 与 200/201 的 `usage.web_fetch_requests` 均为 1；201 时 `tool_fetch=1` 同 200；
- 结论：chat 路径想省钱不能靠“避开 200”，要靠减少 token（关 thinking、单工具、压缩少请求、放宽轮询）；“非 200 不计费”只适用于独立 Fetch API。

## 7. 延迟样本（协议层单次调用）

| 条件 | 总耗时 | 备注 |
|---|---|---|
| 默认（thinking 开） | 1.2–5.5s | usage 显示 thinking_tokens 75–360 |
| `thinking: disabled` | 0.64–1.40s | out≈7 tokens |
| 同上但踩到隧道长尾 | 9.9–10.3s | `fetch` 耗时精确落在 9.87–10.01s，疑似内部 10s 重试超时 |
| 同 fetcher 抓 `example.com` | 0.3–1.3s | 无长尾；说明长尾在 临时隧道 链路侧 |

`thinking: disabled` 后一次正常 beacon：tool_use 0.2–0.6s，fetch_done 0.3–0.8s，text 完成 0.6–1.4s。

