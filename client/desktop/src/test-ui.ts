// Test helpers for the redesigned shell: top navigation, the "⋯" menu on each
// assistant row, and the assistant detail page.
import { screen, within } from "@testing-library/react";
import userEvent from "@testing-library/user-event";

type Destination = "首页" | "用量" | "设置" | "Skills" | "MCP 服务" | "提示词";

/** Navigates with the top bar. Extensions live under 扩展 as sub-pages. */
export async function goTo(destination: Destination) {
  const nav = within(await screen.findByRole("navigation", { name: "主导航" }));
  if (destination === "设置") {
    await userEvent.click(screen.getByRole("button", { name: /^设置/ }));
    return;
  }
  if (destination === "首页" || destination === "用量") {
    await userEvent.click(nav.getByRole("button", { name: destination }));
    return;
  }
  await userEvent.click(nav.getByRole("button", { name: "扩展" }));
  const tab = { Skills: "技能 Skills", "MCP 服务": "外部工具 MCP", 提示词: "提示词" }[destination];
  await userEvent.click(await screen.findByRole("button", { name: tab }));
}

/** Opens an assistant's "⋯" menu on the home page. */
export async function openMenu(name: string) {
  await userEvent.click(await screen.findByRole("button", { name: `更多操作 · ${name}` }));
  return screen.findByRole("menu");
}

/** Opens the "⋯" menu and picks an item. */
export async function pickMenu(name: string, item: string | RegExp) {
  const menu = await openMenu(name);
  await userEvent.click(within(menu).getByRole("menuitem", { name: item }));
}

/** Opens the assistant detail page on a tab via the "⋯" menu. */
export async function openDetail(name: string, tab: "模型与价格" | "版本与组件" | "连接与排障" = "模型与价格") {
  await pickMenu(name, "助手详情");
  if (tab !== "模型与价格") await userEvent.click(await screen.findByRole("tab", { name: tab }));
  return screen.findByRole("region", { name: "助手详情" });
}
