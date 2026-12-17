// SPDX-License-Identifier: AGPL-3.0-or-later
// The client of @modelcontextprotocol/client, the 2.x line of the TypeScript SDK, for
// TestSDKClients (../../sdk_test.go): node reads this module on its standard input, in the
// directory where installer.sh installed the package. Pinned to 2026-07-28, it opens with
// server/discover, never initialize. It prints its report on the last line; the test judges it.
import { readFileSync } from "node:fs";
import { Client, StreamableHTTPClientTransport } from "@modelcontextprotocol/client";

const bearer = process.env.ZCSNG_MCP_BEARER;

async function connect(url) {
  const transport = new StreamableHTTPClientTransport(new URL(url), {
    requestInit: { headers: { Authorization: `Bearer ${bearer}` } },
  });
  const client = new Client(
    { name: "zcs-ng-sdk-test", version: "1" },
    { versionNegotiation: { mode: { pin: "2026-07-28" } } },
  );
  await client.connect(transport);
  return client;
}

async function step(name, client, tool, args) {
  try {
    const r = await client.callTool({ name: tool, arguments: args });
    return { step: name, isError: r.isError === true, structured: r.structuredContent ?? null };
  } catch (e) {
    return { step: name, threw: String(e?.message ?? e) || "thrown" };
  }
}

const pkg = JSON.parse(readFileSync("node_modules/@modelcontextprotocol/client/package.json", "utf8"));
const report = { sdk: pkg.version, listed: [], steps: [] };

const client = await connect(process.env.ZCSNG_MCP_URL);
const { tools } = await client.listTools(); // the outputSchemas the SDK validates with
report.listed = tools.map((t) => ({ name: t.name, outputSchema: t.outputSchema ?? null }));
report.steps.push(await step("folders", client, "mail_folders", {}));
const search = await step("search", client, "mail_search", { limit: 50 });
report.steps.push(search);
for (const item of search.structured?.items ?? []) {
  report.steps.push(await step("read", client, "mail_read", { id: item.id }));
}
report.steps.push(await step("problem", client, "mail_read", { id: "unknown" }));
await client.close();

const double = await connect(process.env.ZCSNG_MCP_URL_OUT_OF_SCHEMA);
await double.listTools();
report.steps.push(await step("out-of-schema-search", double, "mail_search", { limit: 50 }));
report.steps.push(await step("out-of-schema-problem", double, "mail_read", { id: "unknown" }));
await double.close();

console.log(JSON.stringify(report));
