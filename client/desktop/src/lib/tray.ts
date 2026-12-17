import { invoke } from "@tauri-apps/api/core";
import { listen } from "@tauri-apps/api/event";
import type { Agent } from "./desktop";

export interface TrayPrefs {
  closeToTray: boolean;
  notify: boolean;
}

export const defaultTrayPrefs: TrayPrefs = { closeToTray: true, notify: true };

/** Preferences plus whether the native tray icon really exists. */
export interface TrayView extends TrayPrefs {
  available: boolean;
}

/** Reads the tray preferences. Outside the native shell there is no tray. */
export async function getTrayPrefs(): Promise<TrayView> {
  try {
    const view = await invoke<Partial<TrayView>>("tray_prefs_get");
    return { ...defaultTrayPrefs, ...view, available: !!view?.available };
  } catch {
    return { ...defaultTrayPrefs, available: false };
  }
}

/** Saves the preferences; rejects (keeping the old choice) when the write fails. */
export async function setTrayPrefs(prefs: TrayPrefs): Promise<TrayView> {
  const view = await invoke<Partial<TrayView>>("tray_prefs_set", { prefs });
  return { ...defaultTrayPrefs, ...view, available: !!view?.available };
}

/** Brings the main window back, e.g. when a tray launch needs the user. */
export async function focusMainWindow(): Promise<void> {
  try {
    const { getCurrentWindow } = await import("@tauri-apps/api/window");
    const win = getCurrentWindow();
    await win.show();
    await win.unminimize();
    await win.setFocus();
  } catch {
    /* Outside the native shell there is no window to restore. */
  }
}

/** Sends a system notification. The native side honours the "notify" preference. */
export async function systemNotify(title: string, body: string): Promise<void> {
  try {
    await invoke("system_notify", { title, body });
  } catch {
    /* Notifications are best effort. */
  }
}

/** The tray menu asks the window to open an assistant; the window does the launch. */
export async function onTrayLaunch(handler: (agent: Agent) => void): Promise<() => void> {
  return listen<{ agent?: string }>("tray-launch", (event) => {
    const agent = event.payload?.agent;
    if (agent === "claude" || agent === "codex") handler(agent);
  });
}
