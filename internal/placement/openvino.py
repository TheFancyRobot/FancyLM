"""Single-slot OpenVINO GenAI text chat worker, run in the selected image."""
import json
import select
import socket
import sys
import threading
import time
import uuid
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer

import openvino_genai as genai

directory, model, port, limit = sys.argv[1:]
limit = int(limit)
pipeline = genai.VLMPipeline(directory, "CPU")
tokenizer = pipeline.get_tokenizer()
lock = threading.Lock()


def disconnected(conn):
    if conn is None:
        return False
    try:
        return bool(select.select([conn], [], [], 0)[0]) and not conn.recv(1, socket.MSG_PEEK)
    except (OSError, ValueError):
        return True


class Guard(genai.StreamerBase):
    def __init__(self, emit, conn=None):
        super().__init__()
        self.conn = conn
        self.canceled = False
        self.invalid = False
        self.text = genai.TextStreamer(tokenizer, emit) if emit else None

    def write(self, ids):
        if disconnected(self.conn):
            self.canceled = True
            return genai.StreamingStatus.CANCEL
        # The affected CPU decoder silently counts padding as generated text.
        if 0 in (ids if isinstance(ids, list) else [ids]):
            self.invalid = True
            return genai.StreamingStatus.CANCEL
        try:
            return self.text.write(ids) if self.text else genai.StreamingStatus.RUNNING
        except OSError:
            self.canceled = True
            return genai.StreamingStatus.CANCEL

    def end(self):
        if self.text and not self.invalid and not self.canceled:
            self.text.end()


def complete(messages, maximum, temperature=0, top_p=1, emit=None, conn=None):
    if not isinstance(messages, list) or not messages or any(
        not isinstance(m, dict) or m.get("role") not in ("user", "assistant", "system")
        or not isinstance(m.get("content"), str) for m in messages
    ):
        raise ValueError("Expected text chat messages")
    if not 0 < maximum <= limit or not 0 <= temperature <= 2 or not 0 < top_p <= 1:
        raise ValueError("Invalid generation limits")
    history = [{"role": m["role"], "content": m["content"]} for m in messages]
    with lock:
        if disconnected(conn):
            raise ConnectionError("Client disconnected")
        prompt = tokenizer.apply_chat_template(history, True)
        if tokenizer.encode(prompt, add_special_tokens=False).input_ids.size + maximum > limit:
            raise ValueError("Prompt and requested generation exceed context")
        cfg = pipeline.get_generation_config()
        cfg.apply_chat_template = False
        cfg.max_new_tokens = maximum
        cfg.do_sample = temperature > 0
        if cfg.do_sample:
            cfg.temperature, cfg.top_p = temperature, top_p
        guard = Guard(emit, conn)
        result = pipeline.generate(prompt, [], cfg, guard)
        if guard.canceled:
            raise ConnectionError("Client disconnected")
        if guard.invalid or not result.texts or not result.texts[0].strip():
            raise RuntimeError("Invalid OpenVINO output")
        metrics = result.perf_metrics
        n, k = metrics.get_num_input_tokens(), metrics.get_num_generated_tokens()
        return result.texts[0], dict(prompt_tokens=n, completion_tokens=k, total_tokens=n+k)


class Chat(BaseHTTPRequestHandler):
    timeout = 30
    streaming = False

    def reply(self, body, status=200):
        self.send_response(status)
        self.send_header("Content-Type", "application/json")
        self.end_headers()
        self.wfile.write(json.dumps(body).encode())

    def do_GET(self):
        if self.path == "/health":
            self.reply({"status": "ok"})
        elif self.path == "/v1/models":
            self.reply({"object": "list", "data": [{"object": "model", "id": model,
                        "owned_by": "openvino", "context_length": limit}]})
        else:
            self.send_error(404)

    def event(self, body):
        if not self.streaming:
            self.send_response(200)
            self.send_header("Content-Type", "text/event-stream")
            self.end_headers()
            self.streaming = True
        self.wfile.write(("data: " + json.dumps(body) + "\n\n").encode())

    def do_POST(self):
        if self.path != "/v1/chat/completions":
            return self.send_error(404)
        try:
            size = int(self.headers.get("Content-Length", "0"))
            if not 0 < size <= 8 * 1024**2:
                raise ValueError("Expected a JSON body up to 8 MiB")
            req = json.loads(self.rfile.read(size))
            if not isinstance(req, dict) or req.get("n", 1) != 1 or any(
                req.get(key) for key in ("tools", "response_format", "stop", "logprobs")
            ):
                raise ValueError("Only single-response text chat is supported")
            stream = req.get("stream", False)
            base = dict(id="chatcmpl-"+uuid.uuid4().hex, model=model, created=int(time.time()),
                        object="chat.completion.chunk" if stream else "chat.completion")

            def emit(text):
                if text:
                    delta = {"content": text}
                    if not self.streaming:
                        delta["role"] = "assistant"
                    self.event(dict(base, choices=[dict(index=0, delta=delta, finish_reason=None)]))
                return False

            maximum = int(req.get("max_completion_tokens", req.get("max_tokens", 512)))
            text, usage = complete(req.get("messages"), maximum, float(req.get("temperature", 0)),
                                   float(req.get("top_p", 1)), emit if stream else None, self.connection)
            finish = "length" if usage["completion_tokens"] >= maximum else "stop"
            if stream:
                self.event(dict(base, choices=[dict(index=0, delta={}, finish_reason=finish)]))
                if (req.get("stream_options") or {}).get("include_usage"):
                    self.event(dict(base, choices=[], usage=usage))
                self.wfile.write(b"data: [DONE]\n\n")
            else:
                message = dict(role="assistant", content=text)
                self.reply(dict(base, choices=[dict(index=0, message=message, finish_reason=finish)], usage=usage))
        except (ConnectionError, TimeoutError):
            return
        except Exception as exc:
            status = 400 if isinstance(exc, (ValueError, TypeError, OverflowError)) else 502
            err = {"error": {"message": str(exc) if status == 400 else "OpenVINO generation failed"}}
            if self.streaming:
                self.event(err)
            else:
                self.reply(err, status)


if __name__ == "__main__":
    answer, _ = complete([dict(role="user", content="What is 19 + 23? Reply with just the number.")], 16)
    if answer.strip() != "42":
        raise RuntimeError("OpenVINO self-test failed")
    ThreadingHTTPServer(("127.0.0.1", int(port)), Chat).serve_forever()
