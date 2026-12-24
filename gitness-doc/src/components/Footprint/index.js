import { useMemo } from "react";
import useDocusaurusContext from "@docusaurus/useDocusaurusContext";
import data from "@site/src/data/benchmark.json";

// The memory and the images of GitLab CE and of Gitness, from the results of benchmark/run.py.
const texts = {
  en: { ram: "Memory at rest", images: "Docker images", all: "Gitness and PostgreSQL", own: "Gitness alone (API and interface)", note: "GitLab's image holds everything it needs, PostgreSQL included.", times: (n) => `${n} times less` },
  fr: { ram: "Mémoire au repos", images: "Images Docker", all: "Gitness et PostgreSQL", own: "Gitness seul (API et interface)", note: "L'image de GitLab contient tout ce dont il a besoin, PostgreSQL compris.", times: (n) => `${n} fois moins` },
};

function Panel({ title, rows, unit, big, lang, times }) {
  const max = Math.max(...rows.map((r) => r.value));
  const show = (v) => (v >= 1000 ? `${(v / (unit.startsWith("Mi") ? 1024 : 1000)).toLocaleString(lang, { maximumFractionDigits: 1, minimumFractionDigits: 1 })} ${big}` : `${v} ${unit}`);
  return (
    <div className="bench-panel">
      <h3>{title} <small>{times}</small></h3>
      <ul>
        {rows.map((r) => (
          <li key={r.name}>
            <span className="bench-name">{r.name}</span>
            <span className="bench-row"><span className={`bench-bar${r.ours ? " bench-ours" : ""}`} style={{ width: `${(r.value / max) * 100}%` }} aria-hidden="true" /><strong>{show(r.value)}</strong></span>
          </li>
        ))}
      </ul>
    </div>
  );
}

export default function Footprint() {
  const lang = useDocusaurusContext().i18n.currentLocale;
  const t = texts[lang] || texts.en;
  const [ram, images] = useMemo(() => [data.idle_mib, data.images_mb].map((d) => ({ gitlab: d.gitlab, own: d.api + d.ui, all: d.api + d.ui + d.postgres })), []);
  const rows = (d) => [{ name: "GitLab CE", value: d.gitlab }, { name: t.all, value: d.all, ours: true }, { name: t.own, value: d.own, ours: true }];
  const mo = lang === "fr" ? ["Mo", "Go", "Mio", "Gio"] : ["MB", "GB", "MiB", "GiB"];
  return (
    <figure className="bench">
      <div className="bench-panels">
        <Panel title={t.ram} rows={rows(ram)} unit={mo[2]} big={mo[3]} lang={lang} times={t.times(Math.floor(ram.gitlab / ram.all))} />
        <Panel title={t.images} rows={rows(images)} unit={mo[0]} big={mo[1]} lang={lang} times={t.times(Math.floor(images.gitlab / images.all))} />
      </div>
      <figcaption>GitLab CE {data.gitlab}, Gitness {data.gitness}. {t.note}</figcaption>
    </figure>
  );
}
