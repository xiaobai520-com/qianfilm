import type { z } from "./deps/nodesScaffold/runtime";

/** 报错时告诉模型「你给的是什么类型」，比只说「格式不对」有用得多。 */
function describeActual(value: unknown): string {
  if (value === undefined) return "缺失";
  if (value === null) return "null";
  if (Array.isArray(value)) return `数组(${value.length}项)`;
  if (typeof value === "object") {
    const keys = Object.keys(value as Record<string, unknown>);
    return `对象(${keys.slice(0, 4).join(",")}${keys.length > 4 ? "…" : ""})`;
  }
  if (typeof value === "string") return `字符串"${value.slice(0, 20)}${value.length > 20 ? "…" : ""}"`;
  if (typeof value === "number") return `数字${value}`;
  return typeof value;
}

// ACT: 工具参数不合规时给中文说明（字段路径+原因），不把zod的原始JSON抛给模型或显示给用户。
export function describeToolArgsError(name: string, error: z.ZodError) {
  const issues = error.issues.slice(0, 6).map(issue => {
    const path = issue.path.length ? issue.path.join(".") : "参数";
    switch (issue.code) {
      case "too_big": return issue.origin === "array" || issue.origin === "set" ? `${path}最多${issue.maximum}项` : issue.origin === "string" ? `${path}最多${issue.maximum}个字` : `${path}不能超过${issue.maximum}`;
      case "too_small": return issue.origin === "array" || issue.origin === "set" ? `${path}至少${issue.minimum}项` : issue.origin === "string" ? `${path}至少${issue.minimum}个字` : `${path}不能小于${issue.minimum}`;
      case "invalid_type": return `${path}应为${issue.expected}`;
      case "unrecognized_keys": return `${path}有不支持的字段：${issue.keys.join("、")}`;
      case "invalid_value": return `${path}只能取${issue.values.map(value => JSON.stringify(value)).join("/")}`;
      // zod 4 的 invalid_type / 自定义 refine 有时只给 "Invalid input"，
      // 不给 expected。直接透出英文对用户没有任何帮助，这里补上字段名。
      case "invalid_type": return `${path}应为${issue.expected ?? "对象或数字"}，实际是${describeActual(issue.input)}`;
      default: return /^Invalid input$/i.test(String(issue.message)) ? `${path}格式不对（${describeActual(issue.input)}）` : `${path}：${issue.message}`;
    }
  });
  const hint = repairHint(name, error);
  return `${name}参数不符合要求：${issues.join("；")}${error.issues.length > 6 ? "等" : ""}${hint ? "。" + hint : ""}`;
}

/**
 * 把「参数错了」翻译成「这条调用该怎么改」。
 *
 * 这几类错误在真实对话里反复出现，而它们全都可以靠改参数解决 ——
 * 只要模型知道改哪里。以前只报「position应为object」，模型下一轮还是写数组。
 * 现在直接给出可复制的正确形状，通常一轮就能修回来。
 */
function repairHint(name: string, error: z.ZodError): string {
  const hints = new Set<string>();
  for (const issue of error.issues) {
    const path = issue.path.join(".");
    const message = String(issue.message ?? "");
    // 只有「确实是坐标字段、但类型不对」才提示写法。之前把 invalid_type 一律
    // 当坐标错，导致 scale=0、extrude 自交这些跟坐标无关的错也附带坐标建议，
    // 模型会被带偏。
    const isVectorField = /^(position|rotation|scale|offset|path\.\d+|vertices\.\d+|profile\.\d+)$/.test(path) || /vector/i.test(path);
    if (isVectorField && (issue.code === "invalid_type" || /Invalid input/.test(message))) {
      hints.add("坐标写成 {\"x\":0,\"y\":0,\"z\":0} 或 [x,y,z]，不要写成 \"0,1,0\" 之外的其它形式");
    }
    if (/仅用于tube/.test(message)) hints.add("shape=tube 才能带 path/radius；其余形状请删掉这两个字段，或把 shape 改成 tube");
    if (/仅用于lathe或extrude/.test(message)) hints.add("profile 只用于 lathe/extrude；其余形状删掉 profile");
    if (/仅用于extrude/.test(message)) hints.add("depth 只用于 extrude；其余形状删掉 depth");
    if (/仅用于mesh/.test(message)) hints.add("vertices/indices 只用于 mesh；其余形状删掉它们");
    if (/必须提供profile/.test(message)) hints.add("lathe 给 [{x:半径,y:高度},…]（x 是半径不能为负），extrude 给三维轮廓点");
    if (/必须提供path/.test(message)) hints.add("tube 必须给 path，至少两个不相邻的三维点");
    if (/必须提供vertices/.test(message)) hints.add("mesh 必须给 vertices，至少三个点，每三个点组成一个三角形");
    if (/不能全部重合|不能自交|不能包含重合|必须围成非零面积/.test(message)) hints.add("轮廓点不能重复或交叉，先画一个简单凸多边形再细分");
    if (/有不支持的字段/.test(message)) hints.add("删掉多余字段后重发，不要照抄旧参数");
    if (/只能取/.test(message)) hints.add("shape 只能取 box/sphere/cylinder/cone/torus/capsule/lathe/mesh/extrude/tube 之一");
    if (/至少/.test(message) && /parts/.test(path)) hints.add("parts 至少要有一个部件");
    if (/最多12个不同模型|最多12个不同生成模型/.test(message)) hints.add("把本轮的生成模型拆成两批调用");
    // zod 的原始 message 是英文（"Too small: expected number to be >=0.001"），
    // 中文文案是 describeToolArgsError 另外拼的，所以这里按 code + 路径判断。
    if (issue.code === "too_small" && /scale/.test(path)) hints.add("scale 每轴都要 > 0（至少 0.001），不要给 0 或负数");
    else if (issue.code === "too_small" && /coordinate|position|rotation|\.x$|\.y$|\.z$/.test(path)) hints.add("坐标超出允许范围（模型局部坐标限 ±100）");
  }
  if (name === "createModel" && hints.size === 0) hints.add("definition.parts 每一项只需要 shape，其余字段按形状选填；普通人物请改用 addAsset");
  return [...hints].slice(0, 3).join("；");
}

export function parseToolArgs<Schema extends z.ZodType>(name: string, schema: Schema, value: unknown): z.output<Schema> {
  const result = schema.safeParse(value);
  if (result.success) return result.data;
  throw new Error(describeToolArgsError(name, result.error));
}