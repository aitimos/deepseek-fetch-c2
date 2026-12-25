#!/usr/bin/env python3
"""
ds_ask.py — DeepSeek 服务端工具(deepseek_web_search / deepseek_read_url) 客户端

走 /anthropic/v1/messages 接口, 用服务端托管工具代替以前的 /v1/tools/fetch。
只依赖标准库, 不需要 requests。

用法:
    export DEEPSEEK_API_KEY=sk-xxx

    # 联网问答(默认开启 web_search + read_url)
    ds_ask.py "DeepSeek V4.1 有哪些更新？"

    # 只读某个网页(替代老 fetch 工具)
    ds_ask.py --fetch https://example.com/article

    # 只要正文原文, 不要总结
    ds_ask.py --fetch https://example.com --raw

    # 关掉思考 / 只看工具调用轨迹
    ds_ask.py --no-thinking "今天 A 股涨了吗"
    ds_ask.py --trace "OpenAI 最近发布了什么"

    # 输出机器可读 JSON(聚合所有事件)
    ds_ask.py --json "问题" > out.json
"""

from __future__ import annotations

import argparse
import json
import os
import sys
import urllib.error
import urllib.request

API_URL = "https://api.deepseek.com/anthropic/v1/messages"
DEFAULT_MODEL = "deepseek-flash"

# 简单的 ANSI 着色; 非 tty 时自动关闭
class Ansi:
    enabled = sys.stdout.isatty()

    @classmethod
    def _wrap(cls, code: str, s: str) -> str:
        return f"\033[{code}m{s}\033[0m" if cls.enabled else s

    @classmethod
    def dim(cls, s: str) -> str:
        return cls._wrap("2", s)

    @classmethod
    def bold(cls, s: str) -> str:
        return cls._wrap("1", s)

    @classmethod
    def cyan(cls, s: str) -> str:
        return cls._wrap("36", s)

    @classmethod
    def yellow(cls, s: str) -> str:
        return cls._wrap("33", s)


def build_tools(use_search: bool, use_read_url: bool) -> list[dict]:
    tools = []
    if use_search:
        tools.append({"type": "deepseek_web_search", "name": "deepseek_web_search"})
    if use_read_url:
        tools.append({"type": "deepseek_read_url", "name": "deepseek_read_url"})
    return tools


def iter_sse(resp):
    """从 HTTP 响应流式解析 SSE, 产出 (event, data_dict)。"""
    event = None
    for raw in resp:
        line = raw.decode("utf-8", "replace").rstrip("\r\n")
        if not line:
            event = None
            continue
        if line.startswith(":"):  # 注释/心跳
            continue
        if line.startswith("event:"):
            event = line[6:].strip()
            continue
        if line.startswith("data:"):
            payload = line[5:].strip()
            if payload == "[DONE]":
                return
            try:
                data = json.loads(payload)
            except json.JSONDecodeError:
                continue
            yield event, data


def stream_chat(
    api_key: str,
    messages: list[dict],
    model: str = DEFAULT_MODEL,
    thinking: bool = True,
    use_search: bool = True,
    use_read_url: bool = True,
    max_tokens: int | None = None,
    quiet: bool = False,
    trace: bool = False,
):
    """发起一次流式请求, 边打印边收集。返回聚合结果 dict。"""
    body: dict = {
        "model": model,
        "messages": messages,
        "stream": True,
        # Anthropic 接口要求 max_tokens; 给足空间让模型把长任务跑完
        "max_tokens": max_tokens or 32000,
    }
    if thinking:
        body["thinking"] = {"type": "enabled"}
    tools = build_tools(use_search, use_read_url)
    if tools:
        body["tools"] = tools

    req = urllib.request.Request(
        API_URL,
        data=json.dumps(body).encode("utf-8"),
        headers={
            "Content-Type": "application/json",
            "x-api-key": api_key,
            "anthropic-version": "2023-06-01",
            "Accept": "text/event-stream",
        },
        method="POST",
    )

    out = {"text": "", "thinking": "", "tool_calls": [], "usage": {}, "stop_reason": None}

    # 当前打开的内容块: index -> type
    blocks: dict[int, str] = {}
    in_text = False
    at_line_start = True

    def w(s: str, end: str = "") -> None:
        if quiet:
            return
        nonlocal at_line_start
        sys.stdout.write(s + end)
        sys.stdout.flush()
        at_line_start = s.endswith("\n") if s else at_line_start

    try:
        with urllib.request.urlopen(req, timeout=900) as resp:
            for _ev, d in iter_sse(resp):
                t = d.get("type")

                if t == "content_block_start":
                    idx = d.get("index", 0)
                    cb = d.get("content_block", {})
                    ctype = cb.get("type", "")
                    blocks[idx] = ctype
                    in_text = ctype == "text"

                    if ctype == "server_tool_use":
                        name = cb.get("name", "?")
                        tool_input = cb.get("input", {})
                        out["tool_calls"].append({"name": name, "input": tool_input})
                        if not quiet:
                            if not at_line_start:
                                w("\n")
                            action = tool_input.get("action", "")
                            detail = (
                                " ".join(tool_input.get("queries", []))
                                or tool_input.get("url", "")
                                or json.dumps(tool_input, ensure_ascii=False)
                            )
                            w(Ansi.cyan(f"[tool] {name} action={action}") + " " + Ansi.dim(str(detail)) + "\n")

                    elif ctype == "web_search_tool_result":
                        results = cb.get("content", [])
                        n = len(results) if isinstance(results, list) else 0
                        if trace:
                            for r in results if isinstance(results, list) else []:
                                w(Ansi.dim(f"       · {r.get('title', '')} {r.get('url', '')}\n"))
                        if not quiet:
                            w(Ansi.dim(f"       ↳ {n} 条搜索结果\n"))

                    elif ctype == "web_fetch_tool_result":
                        content = cb.get("content", {})
                        doc = (content.get("content") or {}).get("title") if isinstance(content, dict) else None
                        url = content.get("url", "") if isinstance(content, dict) else ""
                        if trace:
                            w(Ansi.dim(f"       · fetched {url} | {doc or ''}\n"))
                        if not quiet:
                            w(Ansi.dim(f"       ↳ 已读取 {url or doc or '页面'}\n"))

                    elif ctype == "thinking" and not quiet:
                        # thinking 块整段做 dim 输出, 由 delta 驱动
                        pass

                elif t == "content_block_delta":
                    idx = d.get("index", 0)
                    delta = d.get("delta", {})
                    dtype = delta.get("type")

                    if dtype == "thinking_delta":
                        chunk = delta.get("thinking", "")
                        out["thinking"] += chunk
                        if trace:
                            w(Ansi.dim(chunk))
                    elif dtype == "text_delta":
                        chunk = delta.get("text", "")
                        out["text"] += chunk
                        w(chunk)
                    elif dtype == "input_json_delta":
                        pass  # 工具入参已由 content_block_start 一次性给出

                elif t == "content_block_stop":
                    idx = d.get("index", 0)
                    if blocks.get(idx) == "text":
                        w("\n")
                    if blocks.get(idx) == "thinking" and trace:
                        w("\n")
                    blocks.pop(idx, None)

                elif t == "message_delta":
                    if d.get("delta", {}).get("stop_reason"):
                        out["stop_reason"] = d["delta"]["stop_reason"]
                    if d.get("usage"):
                        out["usage"].update(d["usage"])

                elif t == "message_start":
                    usage = d.get("message", {}).get("usage")
                    if usage:
                        out["usage"].update(usage)

                elif t == "error":
                    err = d.get("error", {})
                    print(f"\n[stream error] {err.get('type')}: {err.get('message')}", file=sys.stderr)
                    out["error"] = err
    except urllib.error.HTTPError as e:
        detail = e.read().decode("utf-8", "replace")
        raise SystemExit(f"HTTP {e.code}: {detail[:600]}")
    except urllib.error.URLError as e:
        raise SystemExit(f"网络错误: {e.reason}")

    return out


def print_usage(u: dict) -> None:
    if not u:
        return
    bits = [f"in={u.get('input_tokens')}", f"out={u.get('output_tokens')}"]
    st = u.get("server_tool_use")
    if st:
        bits.append(
            f"search={st.get('web_search_requests', 0)} fetch={st.get('web_fetch_requests', 0)}"
        )
    if u.get("cache_read_input_tokens"):
        bits.append(f"cache_hit={u['cache_read_input_tokens']}")
    print(Ansi.dim("  usage: " + " ".join(str(b) for b in bits)), file=sys.stderr)


FETCH_PROMPT_RAW = (
    "请使用 deepseek_read_url 读取这个 URL：{url}\n"
    "然后把页面正文**原样**输出：第一行给出页面标题，然后空一行输出正文。"
    "不要总结、不要评论、不要补充你自己的解释。如果读取失败，直接说明失败原因。"
)
FETCH_PROMPT_SUMMARY = (
    "请使用 deepseek_read_url 读取这个 URL：{url}\n"
    "然后用中文简洁总结这篇文章的核心内容，并给出标题和关键要点。"
)


def main() -> int:
    p = argparse.ArgumentParser(
        description="DeepSeek 服务端工具客户端 (web_search / read_url)",
        formatter_class=argparse.RawDescriptionHelpFormatter,
    )
    p.add_argument("prompt", nargs="*", help="问题或指令")
    p.add_argument("--fetch", "-f", metavar="URL", help="只读取指定网页(替代旧 fetch 工具)")
    p.add_argument("--raw", action="store_true", help="配合 --fetch: 输出页面原文而非总结")
    p.add_argument("--model", default=os.environ.get("DEEPSEEK_MODEL", DEFAULT_MODEL))
    p.add_argument("--api-key", default=None, help="DeepSeek API Key（默认读环境变量 DEEPSEEK_API_KEY）")
    p.add_argument("--no-thinking", action="store_true", help="关闭 thinking")
    p.add_argument("--no-search", action="store_true", help="不提供 web_search 工具")
    p.add_argument("--no-read-url", action="store_true", help="不提供 read_url 工具")
    p.add_argument("--max-tokens", type=int, default=None)
    p.add_argument("--quiet", "-q", action="store_true", help="不打印过程, 只输出最终文本")
    p.add_argument("--trace", action="store_true", help="打印思考过程与工具细节")
    p.add_argument("--json", action="store_true", help="输出聚合 JSON")
    args = p.parse_args()

    api_key = args.api_key or os.environ.get("DEEPSEEK_API_KEY")
    if not api_key:
        print(
            "缺少 API Key：请设置环境变量 DEEPSEEK_API_KEY，或使用 --api-key。",
            file=sys.stderr,
        )
        return 2

    if args.fetch:
        tpl = FETCH_PROMPT_RAW if args.raw else FETCH_PROMPT_SUMMARY
        prompt = tpl.format(url=args.fetch)
    elif args.prompt:
        prompt = " ".join(args.prompt)
    else:
        p.print_help()
        return 2

    messages = [{"role": "user", "content": prompt}]

    result = stream_chat(
        api_key=api_key,
        messages=messages,
        model=args.model,
        thinking=not args.no_thinking,
        use_search=not args.no_search,
        use_read_url=not args.no_read_url,
        max_tokens=args.max_tokens,
        quiet=args.quiet,
        trace=args.trace,
    )

    if args.json:
        print(json.dumps(result, ensure_ascii=False, indent=2))
    elif args.quiet:
        print(result["text"])
    else:
        print_usage(result["usage"])

    return 1 if result.get("error") else 0


if __name__ == "__main__":
    raise SystemExit(main())
