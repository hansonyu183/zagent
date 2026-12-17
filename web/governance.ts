import { reactive } from "vue";
import {
  DomainGroup,
  LabelField,
  ListCollection,
  LongTextField,
  ObjectNode,
  PasswordField,
  TextField,
} from "@zerp/ui/model";

type Feedback = (message: string, success?: boolean) => void;
type Fields = Record<string, string>;
const agent = { agent: "Agent 编号" };
const scope = { scope: "范围（enterprise、department:编号 或 agent:编号）" };
const key = { id: "密钥编号" };
const limits = {
  cost: "费用上限（微元）",
  tokens: "Token 上限",
  requests: "请求上限",
};
const periods = Object.fromEntries(
  ["day", "month"].flatMap((period) =>
    Object.entries(limits).map(([k, v]) => [
      period + "." + k,
      (period === "day" ? "日" : "月") + v,
    ]),
  ),
);
const version = { expectedVersion: "预期版本（首次填 0）" };
const writes: [string, string, Fields][] = [
  [
    "create",
    "创建用户或独立 Agent",
    {
      kind: "用户填 user，独立 Agent 填 dedicated",
      id: "Agent 编号",
      department: "部门编号（直属公司填 company）",
      owner: "负责人用户编号（仅独立 Agent 填写）",
      ledger: "主账套",
      operator: "本人或专属操作员编号",
    },
  ],
  ["sync", "从当前 OIT 管理账号同步操作员", {}],
  [
    "associate",
    "关联主账套（仅尚未关联且未启用）",
    { ...agent, ledger: "主账套", operator: "操作员编号" },
  ],
  [
    "department",
    "设置归属部门",
    { ...agent, department: "部门编号（直属公司填 company）" },
  ],
  ["activate", "启用或暂停", { ...agent, enabled: "启用填是，暂停填否" }],
  [
    "template",
    "保存权限模板",
    { name: "模板名", rules: "完整规则，每行一项，例如 tool:files=allow" },
  ],
  ["assign", "应用模板", { ...scope, template: "模板名" }],
  [
    "key",
    "添加或轮换密钥",
    { ...key, provider: "供应商", account: "账号", secret: "新密钥" },
  ],
  ["revoke", "撤销密钥", key],
  [
    "instructions",
    "保存公共指令",
    { ...scope, ...version, content: "指令内容（留空清除，禁止填入密钥）" },
  ],
  [
    "framework",
    "配置运行框架",
    {
      ...agent,
      ...version,
      framework: "框架（freehand、codex、pi）",
      native: "专属配置 JSON（无配置填 {}，禁止填入密钥）",
    },
  ],
  [
    "model",
    "指定模型",
    {
      ...agent,
      key: "密钥编号",
      model: "模型",
      rate: "单价（微元/Token）",
      alternative: "低成本模型",
      lowerRate: "低成本单价",
      switchAt: "切换阈值（日累计微元）",
    },
  ],
  [
    "limits",
    "设置额度（空白或零表示不限）",
    { ...scope, ...periods, concurrent: "并发上限", warn: "预警百分比" },
  ],
];
function field(key: string, label: string) {
  const options = { key, label, readOnly: false, required: false, value: "" };
  return reactive(
    key === "secret"
      ? new PasswordField(options)
      : ["rules", "content", "native"].includes(key)
        ? new LongTextField(options)
        : new TextField(options),
  );
}
function number(value: string) {
  const n = Number(value);
  if (!Number.isSafeInteger(n) || n < 0) throw Error("额度与单价须为非负整数");
  return n;
}
function data(fields: ReturnType<typeof field>[]) {
  const body: Record<string, unknown> = {};
  let native: string | undefined;
  for (const input of fields) {
    const k = input.key;
    const v = ["secret", "content"].includes(k)
      ? input.value
      : input.value.trim();
    if (k === "secret") input.value = "";
    if (k === "native") {
      try {
        JSON.parse(v);
        native = v;
      } catch {
        throw Error("请填写有效的专属配置 JSON");
      }
    } else if (k === "expectedVersion") {
      if (!v) throw Error("请填写预期版本");
      body[k] = number(v);
    } else if (k === "enabled" || k === "peer") {
      if (!["是", "否"].includes(v) && !(k === "peer" && !v))
        throw Error("请填写是或否");
      body[k] = v === "是";
    } else if (k === "rules") {
      body.rules = Object.fromEntries(
        v.split("\n").map((line) => line.split("=").map((x) => x.trim())),
      );
    } else if (k in periods) {
      const [period, name] = k.split(".");
      const group = (body[period] ??= {}) as Record<string, number>;
      group[name] = number(v);
    } else
      body[k] = [
        "concurrent",
        "warn",
        "rate",
        "lowerRate",
        "switchAt",
      ].includes(k)
        ? number(v)
        : v;
  }
  const encoded = JSON.stringify(body);
  // Preserve duplicate keys so the adapter can reject them exactly as for CLI input.
  return native === undefined
    ? encoded
    : encoded.slice(0, -1) + ',"native":' + native + "}";
}
function label(key: string, value: string) {
  return new LabelField({ key, label: key, value });
}

export function governance(
  session: () => string,
  notify: Feedback,
  signOut: () => Promise<void>,
) {
  const inputs: ReturnType<typeof field>[] = [];
  function form(fields: Fields) {
    const values = Object.entries(fields).map(([key, title]) =>
      field(key, title),
    );
    inputs.push(...values);
    return values;
  }
  async function request(action: string, values: ReturnType<typeof field>[]) {
    const token = session();
    const res = await fetch("/governance/" + action, {
      method: "POST",
      headers: {
        Authorization: "Bearer " + token,
        "Content-Type": "application/json",
      },
      body: data(values),
    });
    const id = res.headers.get("X-Operation-ID");
    const result = res.ok ? await res.json() : null;
    if (token !== session()) return;
    if (!res.ok) {
      if (res.status === 401) await signOut();
      const message = (
        {
          400: "请核对字段格式",
          401: "请重新登录",
          403: "拒绝",
          404: "记录不存在",
          409: "配置冲突",
          503: "服务不可用",
        } as Record<number, string>
      )[res.status];
      notify(message + " · " + id);
      return;
    }
    return { id, result };
  }
  function list(key: string, title: string, fields: Fields, edit = false) {
    const values = form(fields);
    const collection: ListCollection = reactive(
      new ListCollection({
        key,
        label: title,
        conditions: new ObjectNode({
          key: "conditions",
          label: "查询条件",
          readOnly: false,
          identity: null,
          printable: false,
          members: values,
          operations: {},
        }),
        columns: edit
          ? [{ key: "item", label: "选择配置项，打开后保存" }]
          : [
              { key: "item", label: "项目" },
              { key: "value", label: "结果" },
              { key: "operation", label: "操作编号" },
            ],
        items: [],
        selected: null,
        draft: null,
        page: 1,
        pageSize: 20,
        total: 0,
        operations: {},
      }),
    );
    if (edit) {
      collection.items = writes.map(([action, title, spec]) => {
        const values = form(spec);
        return new ObjectNode({
          key: action,
          label: title,
          businessType: action,
          identity: action,
          readOnly: false,
          printable: false,
          members: [label("item", title), ...values],
          operations: {
            update: {
              disabled: false,
              async run() {
                const out = await request(action, values);
                if (out) {
                  const revision =
                    out.result.version ?? out.result.desiredVersion;
                  if (spec.expectedVersion && revision !== undefined) {
                    notify("已保存版本 " + revision + " · " + out.id, true);
                  } else notify("已保存 · " + out.id, true);
                }
              },
            },
          },
        });
      });
      collection.total = collection.items.length;
    } else {
      collection.operations.query = {
        disabled: false,
        async run({ page, pageSize }) {
          const owner = session();
          const out = await request(key, values);
          if (owner !== session()) return;
          collection.selected = null;
          collection.items = [];
          collection.total = 0;
          if (!out) return;
          const entries = Object.entries(out.result);
          collection.page = page;
          collection.pageSize = pageSize;
          collection.total = entries.length;
          collection.items = entries
            .slice((page - 1) * pageSize, page * pageSize)
            .map(([k, v]) => {
              const row = v as Record<string, unknown>;
              const item = Array.isArray(out.result) ? String(row.id) : k;
              const value =
                typeof v === "object" && v !== null
                  ? Object.entries(row)
                      .map(
                        ([key, value]) =>
                          key +
                          "=" +
                          (typeof value === "object"
                            ? JSON.stringify(value)
                            : value),
                      )
                      .join(" · ")
                  : String(v);
              return new ObjectNode({
                key: "entry",
                businessType: key,
                label: title,
                identity: k,
                printable: false,
                readOnly: true,
                operations: {},
                members: [
                  label("item", item),
                  label("value", value),
                  label("operation", out.id || ""),
                ],
              });
            });
        },
      };
    }
    return collection;
  }
  const settings = list("settings", "管理配置", {}, true);
  const views = [
    list("agents", "用户与 Agent", {}),
    list("instruction", "公共指令", scope),
    list("configuration", "框架配置", agent),
    list("effective", "生效权限", agent),
    list("check", "策略验证", {
      ...agent,
      resource: "资源或操作",
      ip: "网络目标 IP",
      peer: "是否其他沙箱（是或否）",
    }),
    list("models", "模型与密钥", {}),
    list("usage", "用量与预警", scope),
    list("alerts", "额度告警", {}),
  ];
  return {
    domain: new DomainGroup({
      key: "governance",
      label: "平台治理",
      members: [...views, settings],
    }),
    clear() {
      for (const input of inputs) input.value = "";
      for (const view of views) {
        view.items = [];
        view.total = 0;
        view.selected = null;
        view.page = 1;
      }
      settings.selected = null;
    },
  };
}
