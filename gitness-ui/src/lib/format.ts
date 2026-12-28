import { locale } from "../i18n";

const units: [Intl.RelativeTimeFormatUnit, number][] = [
  ["year", 31536000],
  ["month", 2592000],
  ["week", 604800],
  ["day", 86400],
  ["hour", 3600],
  ["minute", 60],
];

type When = string | number | Date;

export const timeAgo = (date: When) => {
  const s = (new Date(date).getTime() - Date.now()) / 1000;
  const f = new Intl.RelativeTimeFormat(locale, { numeric: "auto" });
  for (const [unit, size] of units) if (Math.abs(s) >= size) return f.format(Math.round(s / size), unit);
  return f.format(Math.round(s), "second");
};

export const dateTime = (date: When) => new Date(date).toLocaleString(locale, { dateStyle: "medium", timeStyle: "short" });
/** A day without an hour ("2026-12-31") isn't moved by the time zone. */
export const day = (date: When) => new Date(String(date).length === 10 ? `${date}T00:00` : date).toLocaleDateString(locale, { dateStyle: "medium" });

export const duration = (seconds?: number | null) => {
  if (seconds == null) return "";
  const s = Math.round(seconds);
  const pad = (n: number) => String(n).padStart(2, "0");
  return `${pad(Math.floor(s / 3600))}:${pad(Math.floor(s / 60) % 60)}:${pad(s % 60)}`;
};

export const bytes = (n?: number | null) => {
  if (n == null) return "";
  const names = ["B", "KiB", "MiB", "GiB", "TiB"];
  let i = 0;
  while (n >= 1024 && i < names.length - 1) [n, i] = [n / 1024, i + 1];
  return `${n.toLocaleString(locale, { maximumFractionDigits: i ? 1 : 0 })} ${names[i]}`;
};

export const slug = (text: string) =>
  text
    .normalize("NFD")
    .replace(/[\u0300-\u036f]/g, "")
    .toLowerCase()
    .replace(/[^a-z0-9_.]+/g, "-")
    .replace(/^[-.]+|[-.]+$/g, "");

/** Black or white, whichever is readable on a color. */
export const textOn = (color?: string | null) => {
  const n = parseInt((color || "").slice(1), 16);
  if (Number.isNaN(n)) return "#fff";
  const [r, g, b] = [n >> 16, (n >> 8) & 255, n & 255].map((v) => ((v /= 255) <= 0.04045 ? v / 12.92 : ((v + 0.055) / 1.055) ** 2.4));
  return 0.2126 * r + 0.7152 * g + 0.0722 * b > 0.179 ? "#18171d" : "#fff";
};

/** Encodes a path of a repository for an address, keeping its slashes. */
export const encPath = (path: string) => path.split("/").map(encodeURIComponent).join("/");

/** The address of the Web IDE, the one of GitLab. */
export const ideUrl = (project: string, branch: string, path = "") => `/-/ide/project/${encPath(project)}/edit/${encPath(branch)}/-/${encPath(path)}`;

/** The text of a file given in Base64, or null when it's binary. */
export const decodeText = (base64: string) => {
  const data = Uint8Array.from(atob(base64), (c) => c.charCodeAt(0));
  if (data.subarray(0, 8000).includes(0)) return null;
  return new TextDecoder().decode(data);
};

export const encodeText = (text: string) => encodeData(new TextEncoder().encode(text));
export const encodeData = (data: Uint8Array) => {
  let out = "";
  for (let i = 0; i < data.length; i += 0x8000) out += String.fromCharCode(...data.subarray(i, i + 0x8000));
  return btoa(out);
};

/** The path of an address given by the API, whatever the host it was written for. */
export const localPath = (url: string) => {
  try {
    const { pathname, search, hash } = new URL(url, window.location.href);
    return pathname + search + hash;
  } catch {
    return "/";
  }
};
