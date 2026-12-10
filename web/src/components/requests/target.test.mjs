// Run with `npm test`, which compiles target.ts first.
import assert from "node:assert/strict";
import { test } from "node:test";
import { target } from "../../../.test-out/components/requests/target.js";

test("an aws step lands on its account's name, or its ID when it has none", () => {
  assert.equal(target("aws", { account_name: "prod-agent", account_id: "123456789012", role: "ReadOnly", region: "us-west-2" }), "prod-agent");
  assert.equal(target("aws", { account_id: "123456789012", role: "ReadOnly" }), "123456789012");
  assert.equal(target("aws", { role: "ReadOnly" }), "");
});

test("a kubectl step lands on its cluster, then its namespace when one is set", () => {
  assert.equal(target("kubectl", { cluster: "fld1", server: "https://10.0.0.1", namespace: "mq" }), "fld1 / mq");
  assert.equal(target("kubectl", { cluster: "fld1", server: "https://10.0.0.1" }), "fld1");
  assert.equal(target("kubectl", { context: "eks-pci-prod-west", namespace: "kube-system" }), "eks-pci-prod-west / kube-system");
});
