# LangGraph project memory example

The graph fetches approved project context before running a deterministic task and can record independent human feedback afterward. It uses LangGraph's in-memory checkpointer. A production graph can supply its own checkpointer and model call.

Start AiveMemory, create a project, and approve a lesson for it. Save the read credential outside the project checkout. [Quickstart](../../README.md#保存审核并检索第一条记忆)

```sh
aivemem credential issue --project demo --name "LangGraph" --capabilities memory:read --output /absolute/private/path/langgraph.token
python -m pip install -r examples/langgraph/requirements.txt
python examples/langgraph/main.py --project demo --token-file /absolute/private/path/langgraph.token --query "依赖锁文件"
```

To record independent verification, issue a project credential with `memory:read,memory:feedback,memory:verify`. Pass the verifier's report or result ID with `--verified-reference`. The feedback node uses the first recalled record and its observed revision. On transient network or server errors, the task still runs and reports whether feedback was saved. [LangGraph memory documentation](https://docs.langchain.com/oss/python/langgraph/add-memory)
