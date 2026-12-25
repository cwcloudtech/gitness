import useDocusaurusContext from "@docusaurus/useDocusaurusContext";
import data from "@site/src/data/scion-benchmark.json";

// What Anthropic does in a day, and what one computer did here. The scale is logarithmic: each line is ten times
// the one before.
const texts = {
  en: {
    title: "In one day",
    names: ["What Anthropic does", "Gitness on one computer"],
    rows: { land: "Changes landed on main", read: "Checkouts, copies of the code" },
    more: (n) => `${n} times what is needed`,
    less: (n) => `${n} times too little`,
    short: { 1e6: "million" },
    note: "Each line of the grid is ten times the one before. For Anthropic, the figures of its article, for September 2026. For Gitness, what this computer did in a few seconds, over a whole day: whole copies of Linux, a project much smaller than Anthropic's.",
  },
  fr: {
    title: "En une journée",
    names: ["Ce que fait Anthropic", "Gitness sur un seul ordinateur"],
    rows: { land: "Changements arrivés sur main", read: "Checkouts, copies du code" },
    more: (n) => `${n} fois ce qu'il faut`,
    less: (n) => `${n} fois trop peu`,
    short: { 1e6: "millions" },
    note: "Chaque ligne de la grille vaut dix fois la précédente. Pour Anthropic, les chiffres de son article, en septembre 2026. Pour Gitness, ce que cet ordinateur a fait en quelques secondes, étendu à une journée entière : des copies complètes de Linux, un projet bien plus petit que celui d'Anthropic.",
  },
};

const width = 460;
const height = 250;
const box = { left: 30, right: 44, top: 14, bottom: 30 };
const [low, high] = [4, 8];
const x = (n) => box.left + ((Math.log10(n) - low) / (high - low)) * (width - box.left - box.right);

export default function ScionNeeds() {
  const lang = useDocusaurusContext().i18n.currentLocale;
  const t = texts[lang] || texts.en;
  const show = (n) => {
    const v = Number(n.toPrecision(2));
    if (v < 1e6) return v.toLocaleString(lang);
    const m = v / 1e6;
    return `${m.toLocaleString(lang)} ${lang === "fr" && m < 2 ? "million" : t.short[1e6]}`;
  };
  const rows = Object.entries(data.day).map(([key, [need, done]], i) => {
    const ratio = done / need;
    const times = Number((ratio > 1 ? ratio : 1 / ratio).toPrecision(1)).toLocaleString(lang);
    return { key, need, done, y: box.top + 62 + i * 100, says: (ratio > 1 ? t.more : t.less)(times) };
  });
  const label = rows.map((r) => `${t.rows[r.key]}: ${t.names[0]} ${show(r.need)}, ${t.names[1]} ${show(r.done)}, ${r.says}`).join(". ");
  return (
    <figure className="bench bench-scale">
      <div className="bench-legend" aria-hidden="true">
        {t.names.map((n, i) => <span key={n}><i className={i ? "bench-ours" : ""} />{n}</span>)}
      </div>
      <div className="bench-panel">
        <h3>{t.title}</h3>
        <svg viewBox={`0 0 ${width} ${height}`} role="img" aria-label={label}>
          {[4, 5, 6, 7, 8].map((p) => (
            <g key={p}>
              <line className="scale-grid" x1={x(10 ** p)} x2={x(10 ** p)} y1={box.top} y2={height - box.bottom} />
              <text x={x(10 ** p)} y={height - 10} textAnchor="middle">{show(10 ** p)}</text>
            </g>
          ))}
          {rows.map((r) => (
            <g key={r.key}>
              <text className="scale-value scale-label" x={box.left} y={r.y - 32}>{t.rows[r.key]}</text>
              <line x1={x(r.need)} x2={x(r.done)} y1={r.y} y2={r.y} />
              <g className="scale-git"><circle cx={x(r.need)} cy={r.y} r="7" /></g>
              <g className="scale-ours"><circle cx={x(r.done)} cy={r.y} r="7" /></g>
              {[r.need, r.done].map((n) => <text key={n} className="scale-value" x={x(n)} y={r.y - 13} textAnchor="middle">{show(n)}</text>)}
              <text x={(x(r.need) + x(r.done)) / 2} y={r.y + 19} textAnchor="middle">{r.says}</text>
            </g>
          ))}
        </svg>
      </div>
      <figcaption>{t.note}</figcaption>
    </figure>
  );
}
