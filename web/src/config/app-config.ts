import packageJson from "../../package.json";

const currentYear = new Date().getFullYear();

export const APP_CONFIG = {
  name: "无尽",
  version: packageJson.version,
  copyright: `© ${currentYear}, 无尽.`,
  meta: {
    title: "无尽 — 自主渗透测试控制台",
    description: "无尽 · LLM 驱动的自主渗透测试系统控制台",
  },
};
