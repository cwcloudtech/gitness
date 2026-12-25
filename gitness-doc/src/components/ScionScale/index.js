import useDocusaurusContext from "@docusaurus/useDocusaurusContext";
import data from "@site/src/data/scion-benchmark.json";

// How the time grows with the number of agents. Up to 20 agents it was measured, then it's a projection:
// git goes on with the slope between 10 and 20 agents, and scion in proportion.
const texts = {
  en: {
    title: "3 changes for each agent, until all is on main",
    agents: "Agents at the same time",
    measured: "Measured",
    projected: "Projection",
    note: "The lower, the better. Each line of the grid is a much longer time than the one below. Nobody ran more than 20 agents here: the dotted part is a calculation.",
    units: { s: "s", min: "min", h: "h", d: "days" },
  },
  fr: {
    title: "3 changements par agent, jusqu'à ce que tout soit sur main",
    agents: "Agents en même temps",
    measured: "Mesuré",
    projected: "Projection",
    note: "Plus c'est bas, mieux c'est. Chaque ligne de la grille est une durée bien plus longue que celle du dessous. Personne n'a lancé plus de 20 agents ici : la partie en pointillés est un calcul.",
    units: { s: "s", min: "min", h: "h", d: "jours" },
  },
};

const middle = ([a, b]) => (a + b) / 2;
const last = 20;
const far = [200, 2000, 20000];

const series = [0, 1].map((i) => {
  // One agent sent 10 changes, the others 3 each.
  const measured = Object.entries(data.git.total_s).map(([n, pair]) => [Number(n), middle(pair[i]) * (n === "1" ? 0.3 : 1)]);
  const [ten, twenty] = measured.slice(-2);
  const slope = i ? 1 : Math.log2(twenty[1] / ten[1]);
  return { name: ["git", "scion"][i], measured, projected: [twenty, ...far.map((n) => [n, twenty[1] * (n / last) ** slope])] };
});

const width = 460;
const height = 340;
const box = { left: 62, right: 14, top: 24, bottom: 44 };
const grid = [1, 60, 3600, 86400, 8640000];
const top = 5e7;
const bottom = 0.3;
const x = (n) => box.left + (Math.log(n) / Math.log(20000)) * (width - box.left - box.right - 12) + 6;
const y = (s) => box.top + (1 - Math.log(s / bottom) / Math.log(top / bottom)) * (height - box.top - box.bottom);
const line = (points) => points.map(([n, s]) => `${x(n).toFixed(1)},${y(s).toFixed(1)}`).join(" ");

export default function ScionScale() {
  const lang = useDocusaurusContext().i18n.currentLocale;
  const t = texts[lang] || texts.en;
  const time = (s) => {
    const [v, unit] = s < 100 && s !== 60 ? [s, "s"] : s < 3600 ? [s / 60, "min"] : s < 86400 ? [s / 3600, "h"] : [s / 86400, "d"];
    return `${v.toLocaleString(lang, { maximumSignificantDigits: 2 })} ${unit === "d" && Math.round(v) === 1 ? t.units.d.slice(0, -1) : t.units[unit]}`;
  };
  const summary = series.map((s) => `${s.name}: ${[...s.measured, ...s.projected.slice(1)].map(([n, v]) => `${n} → ${time(v)}${n > last ? ` (${t.projected.toLowerCase()})` : ""}`).join(", ")}`).join(". ");
  return (
    <figure className="bench bench-scale">
      <div className="bench-legend" aria-hidden="true">
        {series.map((s, i) => <span key={s.name}><i className={i ? "bench-ours" : ""} />{s.name}</span>)}
        <span><svg width="26" height="4"><line x1="0" x2="26" y1="2" y2="2" /></svg>{t.measured}</span>
        <span><svg width="26" height="4"><line x1="0" x2="26" y1="2" y2="2" className="scale-far" /></svg>{t.projected}</span>
      </div>
      <div className="bench-panel">
        <h3>{t.title}</h3>
        <svg viewBox={`0 0 ${width} ${height}`} role="img" aria-label={`${t.title}. ${summary}`}>
          {grid.map((s) => (
            <g key={s}>
              <line className="scale-grid" x1={box.left} x2={width - box.right} y1={y(s)} y2={y(s)} />
              <text x={box.left - 6} y={y(s) + 4} textAnchor="end">{time(s)}</text>
            </g>
          ))}
          {[1, 10, ...far].map((n) => <text key={n} x={x(n)} y={height - box.bottom + 18} textAnchor="middle">{n.toLocaleString(lang)}</text>)}
          <text x={(box.left + width) / 2} y={height - 6} textAnchor="middle">{t.agents}</text>
          {series.map((s, i) => (
            <g key={s.name} className={i ? "scale-ours" : "scale-git"}>
              <polyline className="scale-far" points={line(s.projected)} />
              <polyline points={line(s.measured)} />
              {[...s.measured, ...s.projected.slice(1)].map(([n, v]) => (
                <g key={n}>
                  <circle cx={x(n)} cy={y(v)} r="4" />
                  {n !== 10 && <text className="scale-value" x={x(n) + (n === 1 ? 0 : n === 20000 ? 10 : i ? 8 : 4)} y={y(v) + (i === (n === 1 ? 0 : 1) ? 19 : -10)} textAnchor={n === 20000 || (!i && n > 1) ? "end" : "middle"}>{time(v)}</text>}
                </g>
              ))}
            </g>
          ))}
        </svg>
      </div>
      <figcaption>{t.note}</figcaption>
    </figure>
  );
}
