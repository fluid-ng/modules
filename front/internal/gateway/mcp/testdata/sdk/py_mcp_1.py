# SPDX-License-Identifier: AGPL-3.0-or-later
"""The client of mcp, the 1.x line of the Python SDK, for TestSDKClients (../../sdk_test.go), run by
the interpreter of the virtual environment that installer.sh prepared. It opens with initialize. It
prints its report on the last line; the test judges it."""

import asyncio
import importlib.metadata
import json
import os

import httpx
from mcp import ClientSession
from mcp.client.streamable_http import streamable_http_client

BEARER = os.environ["ZCSNG_MCP_BEARER"]


async def step(name, session, tool, args):
    try:
        r = await session.call_tool(tool, args)
    except Exception as e:  # the SDK's refusal is what the test looks at
        return {"step": name, "threw": str(e) or type(e).__name__}
    return {"step": name, "isError": bool(r.isError), "structured": r.structuredContent}


async def run(url, steps):
    async with httpx.AsyncClient(headers={"Authorization": "Bearer " + BEARER}) as http:
        async with streamable_http_client(url, http_client=http) as (read, write, _):
            async with ClientSession(read, write) as session:
                await session.initialize()
                listed = (await session.list_tools()).tools  # the outputSchemas the SDK validates with
                out = await steps(session)
    return listed, out


async def main():
    report = {"sdk": importlib.metadata.version("mcp"), "listed": [], "steps": []}

    async def real(session):
        r = [await step("folders", session, "mail_folders", {})]
        search = await step("search", session, "mail_search", {"limit": 50})
        r.append(search)
        for item in (search.get("structured") or {}).get("items") or []:
            r.append(await step("read", session, "mail_read", {"id": item["id"]}))
        r.append(await step("problem", session, "mail_read", {"id": "unknown"}))
        return r

    listed, out = await run(os.environ["ZCSNG_MCP_URL"], real)
    report["listed"] = [{"name": t.name, "outputSchema": t.outputSchema} for t in listed]
    report["steps"] += out

    async def double(session):
        return [
            await step("out-of-schema-search", session, "mail_search", {"limit": 50}),
            await step("out-of-schema-problem", session, "mail_read", {"id": "unknown"}),
        ]

    _, out = await run(os.environ["ZCSNG_MCP_URL_OUT_OF_SCHEMA"], double)
    report["steps"] += out
    print(json.dumps(report))


asyncio.run(main())
