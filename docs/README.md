# deepseek-fetch-c2 文档

以 DeepSeek chat 的服务端工具 `deepseek_read_url` 作为跳板实现的 C2 PoC（Go 版）。

## 文档索引

| 文档 | 内容 |
|---|---|
| [architecture.md](architecture.md) | 拓扑、信任边界、完整上线/轮询/任务/回传流程、为什么必须存在 teamserver、持久化模型 |
| [protocol.md](protocol.md) | 线协议（GET 参数、201 响应体、任务 JSON）、分片/压缩/并发、任务状态机、重试/去重/重投、teamserver `/op/*` 接口 |
| [faq.md](faq.md) | 常见问题与结论（fetch 执行位置、数据是否经模型、`--server` 的作用、计费、GET 限制、可靠性、延迟、容量） |
| [fetch-vs-chat.md](fetch-vs-chat.md) | **独立 Fetch API vs Chat 服务端工具**：收费/限速对比、适用场景、独立 Fetch 的 404/200 用法（上传免费、仅任务下发计费） |
| [feasibility.md](feasibility.md) | 可行性实测原始结论：抓取器行为、状态码矩阵、URL 长度、模型复述精确率、计费规则、隧道长尾 |
| [performance.md](performance.md) | 延迟组成、性能影响因素、已采用机制与实测结果 |

## 一句话架构

```
客户机 implant ──HTTPS──> DeepSeek /anthropic/v1/messages
                              │ 模型决定调用 deepseek_read_url
                              ▼
                     DeepSeek 服务端抓取器 ──GET──> teamserver /c2
                              ▲                         │ HTTP 201
                              └── 正文进模型上下文 ◄──────┘ BEGIN:<b64(task)>:END
implant ◄── SSE 里模型原样复述的代码块 ────────────────────┘
操作端 tsctl ──HTTP /op/*──> teamserver（直接连，不经 DeepSeek）
```

