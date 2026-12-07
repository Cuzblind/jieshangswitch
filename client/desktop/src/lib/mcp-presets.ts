import type { McpInput } from "@/lib/desktop";

interface McpPreset {
  label: string;
  category: string;
  description: string;
  requirements: string;
  permissions: string;
  config: Omit<McpInput, "id">;
}

export const MCP_PRESETS: readonly McpPreset[] = [
  {
    label: "Filesystem 文件读写",
    category: "文件",
    description: "在指定目录中搜索、读取和编辑文件。",
    requirements: "Node.js / npx，替换参数中的目录路径",
    permissions: "可读写指定目录。请选择单个项目目录，避免授权主目录。",
    config: {
      name: "filesystem",
      type: "stdio",
      command: "npx",
      args: ["-y", "@modelcontextprotocol/server-filesystem", "/path/to/project"],
    },
  },
  {
    label: "GitHub",
    category: "开发",
    description: "查看仓库、代码、Issue 和 Pull Request。",
    requirements: "GitHub PAT，在 Authorization 中填写 Bearer 和令牌",
    permissions: "远程服务使用令牌的仓库权限。模板使用只读端点。",
    config: {
      name: "github",
      type: "http",
      url: "https://api.githubcopilot.com/mcp/readonly",
      headers: { Authorization: "" },
    },
  },
  {
    label: "Fetch 网页抓取",
    category: "网页",
    description: "获取网页正文并转换为 Markdown。",
    requirements: "uv / uvx，网络访问",
    permissions: "按助手提供的地址发起网络请求。请避免访问私有地址或发送凭据。",
    config: { name: "fetch", type: "stdio", command: "uvx", args: ["mcp-server-fetch"] },
  },
  {
    label: "Memory 知识图谱",
    category: "记忆",
    description: "把实体和关系保存为本地知识图谱，供后续会话检索。",
    requirements: "Node.js / npx，可选填 MEMORY_FILE_PATH",
    permissions: "会在本地持久化写入助手保存的内容。请避免存入凭据。",
    config: {
      name: "memory",
      type: "stdio",
      command: "npx",
      args: ["-y", "@modelcontextprotocol/server-memory"],
    },
  },
  {
    label: "Sequential Thinking",
    category: "推理",
    description: "把复杂问题拆成可回顾和修订的推理步骤。",
    requirements: "Node.js / npx",
    permissions: "本地进程接收助手发送的推理内容。",
    config: {
      name: "sequential-thinking",
      type: "stdio",
      command: "npx",
      args: ["-y", "@modelcontextprotocol/server-sequential-thinking"],
    },
  },
  {
    label: "Playwright 浏览器",
    category: "浏览器",
    description: "浏览网页、操作表单和截图。",
    requirements: "Node.js 20+ / npx，首次使用可能需安装浏览器",
    permissions: "可以点击与提交表单。模板使用隔离浏览器会话。",
    config: {
      name: "playwright",
      type: "stdio",
      command: "npx",
      args: ["-y", "@playwright/mcp@latest", "--isolated"],
    },
  },
  {
    label: "Context7 开发文档",
    category: "文档",
    description: "查找库和框架的版本对应文档与示例。",
    requirements: "网络访问，可选填 Authorization=Bearer 你的 API Key",
    permissions: "发给工具的文档查询会发送到 Context7。",
    config: { name: "context7", type: "http", url: "https://mcp.context7.com/mcp" },
  },
  {
    label: "PostgreSQL",
    category: "数据库",
    description: "查看 PostgreSQL 表结构并查询数据。",
    requirements: "uv / uvx，在 DATABASE_URI 中填写连接串",
    permissions: "模板使用受限模式。请使用仅能读取所需表的数据库账号。",
    config: {
      name: "postgres",
      type: "stdio",
      command: "uvx",
      args: ["postgres-mcp", "--access-mode=restricted"],
      env: { DATABASE_URI: "" },
    },
  },
  {
    label: "Time 时区工具",
    category: "效率",
    description: "查询指定时区的时间并进行跨时区换算。",
    requirements: "uv / uvx",
    permissions: "使用本地时钟和时区数据。",
    config: { name: "time", type: "stdio", command: "uvx", args: ["mcp-server-time"] },
  },
];
