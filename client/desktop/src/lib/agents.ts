import type { Agent } from "./desktop";

/** The two assistants, with the short names used on buttons. */
export const agentsInfo: { agent: Agent; name: string; short: string; description: string }[] = [
  { agent: "claude", name: "Claude Code", short: "Claude", description: "整理资料、读论文、写文档" },
  { agent: "codex", name: "Codex", short: "Codex", description: "写代码、分析表格、自动处理重复任务" },
];
