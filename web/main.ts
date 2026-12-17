/// <reference types="vite/client" />
import { governance } from "./governance";
import { createApp, reactive } from "vue";
import { App } from "@zerp/ui";
import "@zerp/ui/style.css";
import {
  BusinessModel,
  DomainGroup,
  ListCollection,
  ObjectNode,
  PasswordField,
  TextField,
  LabelField,
} from "@zerp/ui/model";

function input(key: string, label: string, required = false) {
  return reactive(
    new TextField({ key, label, value: "", required, readOnly: false }),
  );
}
const operator = input("operator", "登录名（admin 或 账套:操作员）", true);
const password = reactive(
  new PasswordField({
    key: "password",
    label: "密码",
    value: "",
    required: true,
    readOnly: false,
  }),
);
const agent = input("agent", "沙箱 Agent 编号（留空查管理服务）");
const audit = input("audit", "操作编号（回读审计）");
function form(
  key: string,
  label: string,
  members: ObjectNode["members"],
  identity: string | null = null,
) {
  return new ObjectNode({
    businessType: key,
    key,
    label,
    identity,
    members,
    readOnly: identity !== null,
    printable: false,
    operations: {},
  });
}
const columns = [
  { key: "name", label: "实例或操作" },
  { key: "state", label: "状态" },
  { key: "operation", label: "操作编号" },
  { key: "time", label: "启动或审计时间" },
  { key: "actor", label: "操作者摘要" },
];
function lookup(
  key: string,
  label: string,
  columns: ListCollection["columns"],
  filters: ObjectNode["members"],
  run: (input: { page: number; pageSize: number }) => Promise<void>,
): ListCollection {
  return reactive(
    new ListCollection({
      key,
      label,
      columns,
      conditions: form("filters", "查询条件", filters),
      items: [],
      selected: null,
      draft: null,
      page: 1,
      pageSize: 20,
      total: 0,
      operations: { query: { disabled: false, run } },
    }),
  );
}
const instances = lookup(
  "instances",
  "实例状态与审计",
  columns,
  [agent, audit],
  query,
);
const memoryAgent = input("target", "偏好所属 Agent 编号", true);
const memory = lookup(
  "preferences",
  "当前回复偏好",
  [
    { key: "agent", label: "Agent" },
    { key: "preferences", label: "回复偏好" },
    { key: "version", label: "版本" },
    { key: "operation", label: "操作编号" },
  ],
  [memoryAgent],
  queryMemory,
);
const searchAgent = input("agent", "历史所属 Agent 编号", true);
const searchTerm = input("term", "检索词", true);
const historySearch = lookup(
  "search",
  "历史搜索",
  [
    { key: "target", label: "Agent" },
    { key: "conversation", label: "渠道会话编号" },
    { key: "turn", label: "轮次" },
    { key: "message", label: "消息编号" },
    { key: "operation", label: "操作编号" },
  ],
  [searchAgent, searchTerm],
  queryHistory,
);
let token = "";
const platform = governance(() => token, notify, signOut);
function notify(text: string, success = false) {
  model.messages = [
    {
      id: crypto.randomUUID(),
      text,
      level: success ? "success" : "error",
      target: null,
    },
  ];
}
function clearResults(list: ListCollection) {
  list.items = [];
  list.selected = null;
  list.total = 0;
}
function resultRow(
  list: ListCollection,
  key: string,
  id: string,
  values: string[],
) {
  return form(
    key,
    "查询结果",
    list.columns.map(
      ({ key, label }, i) => new LabelField({ key, label, value: values[i] }),
    ),
    id,
  );
}
function showResult(
  list: ListCollection,
  key: string,
  id: string,
  values: string[],
) {
  list.selected = null;
  list.items = [resultRow(list, key, id, values)];
  list.total = 1;
}
async function signOut() {
  const previous = token;
  token = "";
  model.session = { state: "anonymous", owner: null };
  model.messages = [];
  clearResults(instances);
  clearResults(memory);
  clearResults(historySearch);
  historySearch.page = 1;
  searchAgent.value = searchTerm.value = "";
  memoryAgent.value = "";
  memory.conditions.members = [memoryAgent];
  platform.clear();
  agent.value = audit.value = password.value = "";
  if (previous)
    await fetch("/sessions", {
      method: "DELETE",
      headers: { Authorization: "Bearer " + previous },
    });
}
async function signIn() {
  const name = operator.value.trim();
  const split = name.indexOf(":");
  const ledger = split < 0 ? "" : name.slice(0, split);
  if (split === 0) return notify("请填写账套");
  const body = JSON.stringify({
    ledger,
    operator: name.slice(split + 1),
    password: password.value,
  });
  password.value = "";
  const res = await fetch("/sessions", {
    method: "POST",
    headers: { "Content-Type": "application/json" },
    body,
  });
  if (!res.ok)
    return notify(res.status === 401 ? "登录失败" : "认证服务不可用");
  token = (await res.json()).token;
  await query();
  if (token)
    model.session = {
      state: "ready",
      owner: {
        ledger: ledger || "local",
        operator: name.slice(split + 1),
        generation: crypto.randomUUID(),
      },
    };
}
async function query() {
  const current = token;
  const id = audit.value.trim();
  const target = agent.value.trim();
  const path = id
    ? "/operations/" + encodeURIComponent(id)
    : target
      ? "/sandboxes/" + encodeURIComponent(target)
      : "/status";
  const res = await fetch(path, {
    headers: { Authorization: "Bearer " + current },
  });
  const data = res.ok ? await res.json() : null;
  if (current !== token) return;
  if (model.session.state === "anonymous") {
    // The status grant controls the management views, not employee login.
    for (const view of [instances, ...platform.domain.members])
      view.readable = res.ok;
    if (res.status === 403) {
      memory.conditions.members = [
        memoryAgent,
        new LabelField({
          key: "scope",
          label: "查阅范围",
          value: "仅限本人，无管理权限 · " + res.headers.get("X-Operation-ID"),
        }),
      ];
      return;
    }
  }
  if (!res.ok) {
    const message =
      res.status === 403
        ? "无管理权限"
        : res.status === 401
          ? "请重新登录"
          : "查询失败";
    if (
      model.session.state === "anonymous" ||
      res.status === 401 ||
      res.status === 403
    )
      await signOut();
    else clearResults(instances);
    return notify(message + " " + (res.headers.get("X-Operation-ID") || ""));
  }
  const operation = id ? data.id : res.headers.get("X-Operation-ID");
  const state = data.status === "running" ? "运行中" : data.status;
  const values = [
    id ? data.action : target || "管理服务",
    id ? data.code + " " + state : state,
    operation,
    data.startedAt || data.at || "—",
    data.actor || "—",
  ];
  showResult(instances, "instance", operation, values);
}

async function personal(list: ListCollection, target: string, term?: string) {
  clearResults(list);
  model.messages = [];
  const search = term !== undefined;
  if (!target || target === "." || target === "..")
    return notify("请填写有效的 Agent 编号");
  if (search && !term) return notify("请输入检索词");
  const current = token;
  const agent = encodeURIComponent(target);
  const headers = new Headers({ Authorization: "Bearer " + current });
  if (search) headers.set("Content-Type", "application/json");
  const res = await fetch(
    search ? "/history/" + agent + "/search" : "/memory/" + agent,
    {
      headers,
      method: search ? "POST" : "GET",
      body: search ? JSON.stringify({ term }) : undefined,
    },
  );
  const data = res.ok ? await res.json() : null;
  if (current !== token) return;
  const id = res.headers.get("X-Operation-ID") || "";
  if (!res.ok) {
    const message = (
      {
        400: search ? "请核对 Agent 编号和检索词" : "请核对 Agent 编号",
        401: "请重新登录",
        403: search ? "无权搜索该 Agent 的历史" : "无权查阅该 Agent 的偏好",
        409: search ? "无法确定历史归属" : "无法确定偏好归属",
        503: search
          ? "历史搜索服务未接通或暂不可用"
          : "偏好读取服务未接通或暂不可用",
      } as Record<number, string>
    )[res.status];
    if (res.status === 401) await signOut();
    return notify((message || "查询失败") + " · " + id);
  }
  return { id, data };
}
async function queryHistory({
  page,
  pageSize,
}: {
  page: number;
  pageSize: number;
}) {
  const target = searchAgent.value.trim();
  const out = await personal(historySearch, target, searchTerm.value.trim());
  if (!out) return;
  const hits: { messageId: string; conversationId: string; turn: number }[] =
    out.data.hits;
  historySearch.total = hits.length;
  historySearch.page = page;
  historySearch.pageSize = pageSize;
  if (!hits.length) return notify("没有匹配的历史记录 · " + out.id, true);
  historySearch.items = hits
    .slice((page - 1) * pageSize, page * pageSize)
    .map((hit) =>
      resultRow(historySearch, "hit", hit.messageId, [
        target,
        hit.conversationId,
        String(hit.turn),
        hit.messageId,
        out.id,
      ]),
    );
}
async function queryMemory() {
  const target = memoryAgent.value.trim();
  const out = await personal(memory, target);
  if (!out) return;
  const { data, id } = out;
  const summary = Object.entries(data.preferences)
    .map(([name, value]) => name + "：" + value)
    .join("，");
  showResult(memory, "preference", id, [
    target,
    summary || "暂无偏好",
    String(data.version),
    id,
  ]);
}
const model: BusinessModel = reactive(
  new BusinessModel({
    label: "ZAgent 管理",
    brand: { productName: "ZAgent", companyName: "管理服务" },
    authentication: {
      form: form("login", "登录", [operator, password]),
      operations: { signIn: { disabled: false, run: signIn } },
    },
    session: { state: "anonymous", owner: null },
    messages: [],
    work: {
      members: [
        new DomainGroup({
          key: "management",
          label: "实例管理",
          members: [instances],
        }),
        platform.domain,
        new DomainGroup({
          key: "memory",
          label: "个人偏好",
          members: [memory],
        }),
        new DomainGroup({
          key: "history",
          label: "会话历史",
          members: [historySearch],
        }),
      ],
      account: {
        label: "管理账号",
        profile: form("profile", "账户", []),
        password: form("password", "密码", []),
        operations: {
          changePassword: { disabled: true, run() {} },
          signOut: { disabled: false, run: signOut },
        },
      },
    },
  }),
);
createApp(App, { model }).mount("#app");
