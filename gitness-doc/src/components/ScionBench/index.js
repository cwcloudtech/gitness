import useDocusaurusContext from "@docusaurus/useDocusaurusContext";
import data from "@site/src/data/scion-benchmark.json";

// The benchmarks of the scion tutorial. Every bar is the middle of what was measured, and the lowest is the best.
const texts = {
  en: {
    git: { total_s: "Until all is on main", change_s: "For one change, median", refused: "Refused pushes", names: ["git", "scion"], groups: { 1: "1 agent, 10 changes", 10: "10 agents, 30 changes", 20: "20 agents, 60 changes" } },
    server: { read_s: "Read all the files", all_s: "50 agents send 400 changes", change_ms: "50 agents on main, one change", names: ["1.11.4", "1.12.1"], groups: { one: "One client", eight: "8 clients at once, each one", main: "All on main", branches: "Each on its own branch", commit: "Commit", land: "Land on main" } },
    storage: { read_s: "Read all the files", all_s: "50 agents send 400 changes", change_ms: "One agent, one change", names: ["Disk", "S3"], groups: { one: "One client", eight: "8 clients at once, each one", main: "All on main", branches: "Each on its own branch", commit: "Commit", land: "Land on main", big: "Commit of 1 MB" } },
    far: { read_s: "Read all the files, bucket 10 ms away", names: ["1.12.4", "1.12.5"], groups: { first: "One client, empty copy", one: "One client, next times", eight: "8 clients at once, each one" } },
    zstd: { read_s: "8 clients at once, each one", cpu_s: "Processors of the server, for one read", sent_mb: "Sent to one client", names: ["1.12.5", "1.12.6"], groups: { disk: "Packs on the disk", far: "Bucket 10 ms away", one: "97,314 files" } },
    sapling: { clone_s: "Get the whole project", change_s: "One agent alone, one change", total_s: "Until all is on main", refused: "Refused pushes", names: ["git", "Sapling and a git server", "scion"], groups: { clone: "15,573 files", one: "Median", eight: "8 agents, 24 changes" } },
    node: { sent_mb: "Sent by the server", cpu_s: "Processors of the server", time_s: "Until all the clones are done", names: ["Without cache", "With the cache"], groups: { next: "One more clone", empty: "8 clones at once, empty cache", full: "8 clones at once, full cache" } },
    cost: { month_usd: "100 GB for a month, without the requests", names: ["Disk", "S3"], groups: { single: "One machine: EBS gp3 or S3", several: "Several machines: EFS or S3" } },
    note: "The lower the bar, the better.",
  },
  fr: {
    git: { total_s: "Jusqu'à ce que tout soit sur main", change_s: "Pour un changement, médiane", refused: "Push refusés", names: ["git", "scion"], groups: { 1: "1 agent, 10 changements", 10: "10 agents, 30 changements", 20: "20 agents, 60 changements" } },
    server: { read_s: "Lire tous les fichiers", all_s: "50 agents envoient 400 changements", change_ms: "50 agents sur main, un changement", names: ["1.11.4", "1.12.1"], groups: { one: "Un client", eight: "8 clients à la fois, chacun", main: "Tous sur main", branches: "Chacun sur sa branche", commit: "Commit", land: "Land sur main" } },
    storage: { read_s: "Lire tous les fichiers", all_s: "50 agents envoient 400 changements", change_ms: "Un agent, un changement", names: ["Disque", "S3"], groups: { one: "Un client", eight: "8 clients à la fois, chacun", main: "Tous sur main", branches: "Chacun sur sa branche", commit: "Commit", land: "Land sur main", big: "Commit de 1 Mo" } },
    far: { read_s: "Lire tous les fichiers, bucket à 10 ms", names: ["1.12.4", "1.12.5"], groups: { first: "Un client, copie vide", one: "Un client, fois suivantes", eight: "8 clients à la fois, chacun" } },
    zstd: { read_s: "8 clients à la fois, chacun", cpu_s: "Processeurs du serveur, pour une lecture", sent_mb: "Envoyé à un client", names: ["1.12.5", "1.12.6"], groups: { disk: "Packs sur le disque", far: "Bucket à 10 ms", one: "97 314 fichiers" } },
    sapling: { clone_s: "Obtenir tout le projet", change_s: "Un agent seul, un changement", total_s: "Jusqu'à ce que tout soit sur main", refused: "Push refusés", names: ["git", "Sapling et un serveur git", "scion"], groups: { clone: "15 573 fichiers", one: "Médiane", eight: "8 agents, 24 changements" } },
    node: { sent_mb: "Envoyé par le serveur", cpu_s: "Processeurs du serveur", time_s: "Jusqu'à la fin de tous les clones", names: ["Sans cache", "Avec le cache"], groups: { next: "Un clone de plus", empty: "8 clones à la fois, cache vide", full: "8 clones à la fois, cache rempli" } },
    cost: { month_usd: "100 Go pendant un mois, sans les requêtes", names: ["Disque", "S3"], groups: { single: "Une machine : EBS gp3 ou S3", several: "Plusieurs machines : EFS ou S3" } },
    note: "Plus la barre est basse, mieux c'est.",
  },
};

// The last one is ours. Between the first and it, another tool.
const color = (i, names) => (i === names.length - 1 ? "bench-ours" : i ? "bench-other" : "");

const middle = ([a, b]) => (a + b) / 2;

function Panel({ title, groups, labels, names, unit, lang }) {
  const max = Math.max(...Object.values(groups).flat().map(middle));
  const show = (v) => `${v.toLocaleString(lang, unit === "s" || unit === "$" ? { maximumSignificantDigits: 2 } : { maximumFractionDigits: 0 })}${unit && ` ${unit}`}`;
  return (
    <div className="bench-panel">
      <h3>{title}</h3>
      <ul className="bench-columns">
        {Object.entries(groups).map(([key, pair]) => (
          <li key={key}>
            <span className="bench-pair">
              {pair.map(middle).map((v, i) => (
                <span className="bench-column" key={names[i]}>
                  <strong><span className="bench-who">{names[i]} </span>{show(v)}</strong>
                  <span className={`bench-bar ${color(i, names)}`} style={{ height: `${(v / max) * 100}%` }} aria-hidden="true" />
                </span>
              ))}
            </span>
            <span className="bench-name">{labels[key]}</span>
          </li>
        ))}
      </ul>
    </div>
  );
}

export default function ScionBench({ of }) {
  const lang = useDocusaurusContext().i18n.currentLocale;
  const t = texts[lang] || texts.en;
  return (
    <figure className="bench">
      <div className="bench-legend" aria-hidden="true">
        {t[of].names.map((n, i) => <span key={n}><i className={color(i, t[of].names)} />{n}</span>)}
      </div>
      <div className="bench-panels">
        {Object.entries(data[of]).map(([key, groups]) => (
          <Panel key={key} title={t[of][key]} groups={groups} labels={t[of].groups} names={t[of].names} unit={{ s: "s", ms: "ms", usd: "$", mb: lang === "fr" ? "Mo" : "MB" }[key.split("_")[1]] || ""} lang={lang} />
        ))}
      </div>
      <figcaption>{t.note}</figcaption>
    </figure>
  );
}
