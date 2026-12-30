import type { Agent, Prompt } from "@/lib/desktop";

export const PROMPT_MAX_BYTES = 32 * 1024;
export const PROMPT_MAX_NAME_LENGTH = 80;

type PromptDraft = Pick<Prompt, "name" | "content">;

export type PromptImportEntry =
  | { row: number; draft: PromptDraft }
  | { row: number; name: string; error: string };

const encoder = new TextEncoder();

export function measurePrompt(content: string) {
  let characters = 0;
  let ascii = 0;
  for (const char of content) {
    characters += 1;
    if (char.charCodeAt(0) <= 0x7f) ascii += 1;
  }
  // Rough estimate across mixed text. Actual counts depend on the model's tokenizer.
  return { characters, bytes: encoder.encode(content).length, tokens: Math.ceil(ascii / 4 + characters - ascii) };
}

export function validatePromptName(name: string): string {
  if (!name.trim()) return "请输入提示词名称";
  if (Array.from(name).length > PROMPT_MAX_NAME_LENGTH) return "名称最多 80 个字符";
  return "";
}

export function serializePromptLibrary(agent: Agent, prompts: Prompt[]): string {
  return JSON.stringify({ schemaVersion: 1, agent, exportedAt: new Date().toISOString(), prompts }, null, 2);
}

// A file edited outside the client can be larger than one editable prompt.
// Only split on an explicit export. Keep the source and line endings intact.
export function splitPromptLibrary(prompts: Prompt[]): Prompt[] {
  return prompts.flatMap((prompt) => {
    const bytes = encoder.encode(prompt.content);
    if (bytes.length <= PROMPT_MAX_BYTES) return [prompt];
    const decoder = new TextDecoder("utf-8", { ignoreBOM: true, fatal: true });
    const parts: string[] = [];
    for (let start = 0; start < bytes.length;) {
      let end = Math.min(bytes.length, start + PROMPT_MAX_BYTES);
      while (end < bytes.length && (bytes[end] & 0xc0) === 0x80) end--;
      parts.push(decoder.decode(bytes.subarray(start, end)));
      start = end;
    }
    return parts.map((content, index) => {
      const suffix = `（${index + 1}/${parts.length}）`;
      const name = Array.from(prompt.name).slice(0, PROMPT_MAX_NAME_LENGTH - suffix.length).join("") + suffix;
      return { ...prompt, id: `${prompt.id}-${index + 1}`, name, content, enabled: false };
    });
  });
}

function isRecord(value: unknown): value is Record<string, unknown> {
  return value !== null && typeof value === "object" && !Array.isArray(value);
}

export function parsePromptLibrary(json: string): PromptImportEntry[] {
  let data: unknown;
  try {
    data = JSON.parse(json);
  } catch {
    throw new Error("JSON 格式有误，请检查后重试");
  }
  if (!isRecord(data) || data.schemaVersion !== 1 || !Array.isArray(data.prompts)) {
    throw new Error("需要版本 1 的提示词库 JSON（schemaVersion 为 1，prompts 为数组）");
  }

  return data.prompts.map((item: unknown, index: number): PromptImportEntry => {
    const row = index + 1;
    if (!isRecord(item)) return { row, name: "", error: "条目必须是对象" };
    const name = typeof item.name === "string" ? item.name : "";
    const nameError = validatePromptName(name);
    if (nameError) return { row, name, error: nameError };
    if (typeof item.content !== "string") return { row, name, error: "内容必须是文本" };
    if (encoder.encode(item.content).length > PROMPT_MAX_BYTES) {
      return { row, name, error: "内容超过 32 KiB，请先在原助手选择「分段导出 JSON」" };
    }
    // The source assistant, ID and enabled flag are metadata. The destination creates fresh drafts.
    return { row, draft: { name, content: item.content } };
  });
}

export async function exportPromptLibrary(agent: Agent, prompts: Prompt[]): Promise<"clipboard" | "download"> {
  const json = serializePromptLibrary(agent, prompts);
  try {
    await navigator.clipboard.writeText(json);
    return "clipboard";
  } catch {
    // Some desktop webviews restrict clipboard access.
  }
  const urlApi = URL;
  const url = urlApi.createObjectURL(new Blob([json], { type: "application/json" }));
  const link = document.createElement("a");
  link.href = url;
  link.download = `jieshangai-prompts-${agent}.json`;
  document.body.append(link);
  try {
    link.click();
    return "download";
  } finally {
    link.remove();
    window.setTimeout(() => urlApi.revokeObjectURL(url), 1000);
  }
}

export type PromptDiffLine = { type: "same" | "added" | "removed"; text: string };

// Prefix lengths for the longest common subsequence. Each bit marks where
// adding one more line to the prefix increases the subsequence length.
function commonPrefixLengths(before: string[], after: string[]): number[] {
  const positions = new Map<string, bigint>();
  after.forEach((line, index) => {
    positions.set(line, (positions.get(line) ?? 0n) | (1n << BigInt(index)));
  });
  let row = 0n;
  for (const line of before) {
    const matches = positions.get(line);
    if (matches === undefined) continue;
    const candidates = row | matches;
    row = candidates & ~(candidates - ((row << 1n) | 1n));
  }
  const bits = row.toString(2);
  const lengths = [0];
  for (let index = 0; index < after.length; index += 1) {
    lengths.push(lengths[index] + Number(bits[bits.length - 1 - index] === "1"));
  }
  return lengths;
}

function appendLines(output: PromptDiffLine[], type: PromptDiffLine["type"], lines: string[]) {
  for (const text of lines) output.push({ type, text });
}

function appendDiff(output: PromptDiffLine[], before: string[], after: string[]) {
  let start = 0;
  while (start < before.length && start < after.length && before[start] === after[start]) {
    output.push({ type: "same", text: before[start] });
    start += 1;
  }
  let endBefore = before.length;
  let endAfter = after.length;
  while (endBefore > start && endAfter > start && before[endBefore - 1] === after[endAfter - 1]) {
    endBefore -= 1;
    endAfter -= 1;
  }

  const oldLines = before.slice(start, endBefore);
  const newLines = after.slice(start, endAfter);
  if (!oldLines.length || !newLines.length) {
    appendLines(output, "removed", oldLines);
    appendLines(output, "added", newLines);
  } else if (oldLines.length === 1) {
    const match = newLines.indexOf(oldLines[0]);
    if (match === -1) {
      appendLines(output, "removed", oldLines);
      appendLines(output, "added", newLines);
    } else {
      appendLines(output, "added", newLines.slice(0, match));
      appendLines(output, "same", oldLines);
      appendLines(output, "added", newLines.slice(match + 1));
    }
  } else {
    // Split where the best subsequences from the left and right meet. This
    // reconstructs an exact diff without storing a full table of line pairs.
    const middle = Math.floor(oldLines.length / 2);
    const left = oldLines.slice(0, middle);
    const right = oldLines.slice(middle);
    const forward = commonPrefixLengths(left, newLines);
    const backward = commonPrefixLengths(right.slice().reverse(), newLines.slice().reverse());
    let split = 0;
    let score = 0;
    for (let index = 0; index <= newLines.length; index += 1) {
      const candidate = forward[index] + backward[newLines.length - index];
      if (candidate > score) {
        score = candidate;
        split = index;
      }
    }
    if (score === 0) {
      appendLines(output, "removed", oldLines);
      appendLines(output, "added", newLines);
    } else {
      appendDiff(output, left, newLines.slice(0, split));
      appendDiff(output, right, newLines.slice(split));
    }
  }
  appendLines(output, "same", before.slice(endBefore));
}

export function diffPromptLines(current: string, candidate: string): PromptDiffLine[] {
  // Carry the line endings so a missing final newline or CRLF edit is visible.
  const before = current.match(/[^\n]*\n|[^\n]+$/g) ?? [];
  const after = candidate.match(/[^\n]*\n|[^\n]+$/g) ?? [];
  const result: PromptDiffLine[] = [];
  appendDiff(result, before, after);
  return result;
}
