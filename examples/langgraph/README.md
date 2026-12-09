# LangGraph project memory example

The graph fetches approved project context before its task node and records optional independent human feedback afterward. The example runs a deterministic task and uses LangGraph's in-memory thread checkpointer. A production graph can keep its own checkpointer and replace the task node with a model call.

With the Runtime running, create a project and approve a project-scoped lesson using the [quickstart](../../README.md#保存和审核). Issue a read credential and choose an output path outside the project checkout.

```sh
aivemem credential issue --project demo --name "LangGraph" --capabilities memory:read --output /absolute/private/path/langgraph.token
python -m pip install -r examples/langgraph/requirements.txt
python examples/langgraph/main.py --project demo --token-file /absolute/private/path/langgraph.token --query "依赖锁文件"
```

For a verification workflow, issue a dedicated project credential with `memory:read,memory:feedback,memory:verify`. After a person has independently verified the recalled lesson, pass the report or result ID with `--verified-reference`. The feedback node uses the first recalled record and its observed revision. On a temporary network or server error the task still runs, and the output reports whether feedback was saved. [LangGraph memory documentation](https://docs.langchain.com/oss/python/langgraph/add-memory)
