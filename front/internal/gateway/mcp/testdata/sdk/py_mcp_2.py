# SPDX-License-Identifier: AGPL-3.0-or-later
"""The client of mcp, the 2.x line of the Python SDK, for TestSDKClients (../../sdk_test.go), run by
the interpreter of the virtual environment that installer.sh prepared. In mode auto, it probes
server/discover and must settle on 2026-07-28. It prints its report on the last line; the test
judges it."""

import asyncio
import importlib.metadata
import json
import os

import httpx2
from mcp import Client
from mcp.client.streamable_http import streamable_http_client

BEARER = os.environ["ZCSNG_MCP_BEARER"]


async def step(name, client, tool, args):
    try:
        r = await client.call_tool(tool, args)
    except Exception as e:  # the SDK's refusal is what the test looks at
        return {"step": name, "threw": str(e) or type(e).__name__}
    return {"step": name, "isError": bool(r.is_error), "structured": r.structured_content}


async def run(url, steps):
    async with httpx2.AsyncClient(headers={"Authorization": "Bearer " + BEARER}) as http:
        async with Client(streamable_http_client(url, http_client=http), mode="auto") as client:
            listed = (await client.list_tools()).tools  # the outputSchemas the SDK validates with
            out = await steps(client)
    return listed, out


async def main():
    report = {"sdk": importlib.metadata.version("mcp"), "listed": [], "steps": []}

    async def real(client):
        r = [await step("folders", client, "mail_folders", {})]
        search = await step("search", client, "mail_search", {"limit": 50})
        r.append(search)
        for item in (search.get("structured") or {}).get("items") or []:
            r.append(await step("read", client, "mail_read", {"id": item["id"]}))
        r.append(await step("problem", client, "mail_read", {"id": "unknown"}))
        return r

    listed, out = await run(os.environ["ZCSNG_MCP_URL"], real)
    report["listed"] = [{"name": t.name, "outputSchema": t.output_schema} for t in listed]
    report["steps"] += out

    async def double(client):
        return [
            await step("out-of-schema-search", client, "mail_search", {"limit": 50}),
            await step("out-of-schema-problem", client, "mail_read", {"id": "unknown"}),
        ]

    _, out = await run(os.environ["ZCSNG_MCP_URL_OUT_OF_SCHEMA"], double)
    report["steps"] += out
    print(json.dumps(report))


asyncio.run(main())
