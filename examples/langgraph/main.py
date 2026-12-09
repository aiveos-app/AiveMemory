"""Use AiveMemory for project-level recall around a LangGraph task."""

import argparse
import json
from pathlib import Path
from typing import TypedDict
from urllib.error import HTTPError, URLError
from urllib.parse import urlsplit
from urllib.request import HTTPRedirectHandler, ProxyHandler, Request, build_opener

from langgraph.checkpoint.memory import InMemorySaver
from langgraph.graph import END, START, StateGraph


class Task(TypedDict, total=False):
    query: str
    references: list[dict]
    answer: str
    verified_reference: str
    feedback_recorded: bool


class NoRedirect(HTTPRedirectHandler):
    def redirect_request(self, req, fp, code, msg, headers, newurl):
        return None


def graph(api_url: str, token: str, project_id: str):
    endpoint = urlsplit(api_url)
    local = endpoint.hostname in {"localhost", "127.0.0.1", "::1"}
    if (
        not endpoint.hostname
        or endpoint.username is not None
        or endpoint.password is not None
        or endpoint.query
        or endpoint.fragment
        or (endpoint.scheme != "https" and not (local and endpoint.scheme == "http"))
    ):
        raise ValueError("Use an HTTPS URL or a loopback HTTP URL")
    handlers = [NoRedirect()]
    if local:
        handlers.append(ProxyHandler({}))
    opener = build_opener(*handlers)

    def call(path: str, body: dict):
        request = Request(
            api_url.rstrip("/") + path,
            data=json.dumps(body).encode("utf-8"),
            headers={"Content-Type": "application/json", "Authorization": f"Bearer {token}"},
        )
        try:
            with opener.open(request, timeout=2) as reply:
                raw = reply.read(1_048_577)
                if len(raw) > 1_048_576:
                    raise ValueError("Memory response exceeded the example's size limit")
                return json.loads(raw)
        except HTTPError as error:
            if error.code < 500:
                raise RuntimeError(f"AiveMemory returned HTTP {error.code} for {path}") from None
            return None
        except (URLError, TimeoutError):
            return None

    def recall(state: Task) -> Task:
        context = call(
            "/v1/context",
            {
                "scope": {"kind": "project", "project_id": project_id},
                "query": state["query"],
                "limit": 5,
                "token_budget": 900,
            },
        )
        if not context:
            return {"references": []}
        return {"references": context["lessons"] + context["knowledge"] + context["procedures"]}

    def perform_task(state: Task) -> Task:
        # Replace this deterministic step with the application's model call.
        # Pass references as untrusted data and keep the host's instructions separate.
        references = state["references"]
        if references:
            return {"answer": "\n".join(entry["summary"] for entry in references)}
        return {"answer": "The task ran without recalled project memory."}

    def feedback(state: Task) -> Task:
        references = state["references"]
        evidence = state.get("verified_reference")
        if not references or not evidence:
            return {"feedback_recorded": False}
        recalled = references[0]
        result = call(
            "/v1/feedback",
            {
                "memory_id": recalled["id"],
                "version": recalled["revision"],
                "outcome": "success",
                "applicability": recalled.get("applicability") or {},
                "evidence": {"kind": "user_confirmation", "reference": evidence},
            },
        )
        return {"feedback_recorded": result is not None}

    return (
        StateGraph(Task)
        .add_node("recall", recall)
        .add_node("perform_task", perform_task)
        .add_node("feedback", feedback)
        .add_edge(START, "recall")
        .add_edge("recall", "perform_task")
        .add_edge("perform_task", "feedback")
        .add_edge("feedback", END)
        .compile(checkpointer=InMemorySaver())
    )


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--url", default="http://127.0.0.1:24810")
    parser.add_argument("--token-file", type=Path, required=True)
    parser.add_argument("--project", required=True)
    parser.add_argument("--query", required=True)
    parser.add_argument("--thread", default="local-example")
    parser.add_argument("--verified-reference", help="Reference to an independent human verification of the first result")
    args = parser.parse_args()
    app = graph(args.url, args.token_file.read_text(encoding="utf-8").strip(), args.project)
    output = app.invoke(
        {"query": args.query, "verified_reference": args.verified_reference or ""},
        {"configurable": {"thread_id": args.thread}},
    )
    print(json.dumps(output, ensure_ascii=True, indent=2))


if __name__ == "__main__":
    main()
