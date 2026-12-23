import Link from "@docusaurus/Link";
import useBrokenLinks from "@docusaurus/useBrokenLinks";

// The blocks of the home page, from cwmerch.eu: MDX pages (src/pages/**.mdx with
// `wrapperClassName: cwl-page` in the front matter, which removes the MDX page
// container so the sections can go full width). Styles: "Landing pages" in
// src/css/custom.css.

export const Hero = ({ logo, pill, title, actions = [], aside, children }) => (
  <header className="cwl-hero">
    <div className="cwl-hero-grid" aria-hidden="true" />
    <div className={`container cwl-hero-inner ${aside ? "cwl-hero-split" : ""}`}>
      <div>
      {logo && <img className="cwl-hero-logo" src={logo.src} alt={logo.alt || ""} style={logo.height ? { height: logo.height } : undefined} />}
      {pill && <span className="cwl-pill">{pill}</span>}
      <h1 className="cwl-title">{title}</h1>
      <div className="cwl-hero-text">{children}</div>
      {actions.length > 0 && (
        <div className="cwl-actions">
          {actions.map((a, i) => (
            <Link key={a.to} to={a.to} className={`cwl-btn ${i === 0 ? "cwl-btn-primary" : "cwl-btn-ghost"}`}>
              {a.label}
            </Link>
          ))}
        </div>
      )}
      </div>
      {aside && <div className="cwl-hero-aside">{aside}</div>}
    </div>
  </header>
);

export const Section = ({ id, kicker, title, lead, soft = false, narrow = false, center = false, children }) => {
  // Registers the id so that the build's broken anchors check knows it (#demo...).
  useBrokenLinks().collectAnchor(id);
  return (
  <section id={id} className={`cwl-section ${soft ? "cwl-soft" : ""}`}>
    <div className={`container ${narrow ? "cwl-narrow" : ""}`}>
      {(kicker || title || lead) && (
        <div className={`cwl-head ${center ? "cwl-center" : ""}`}>
          {kicker && <p className="cwl-kicker">{kicker}</p>}
          {title && <h2 className="cwl-h2">{title}</h2>}
          {lead && <div className="cwl-lead">{lead}</div>}
        </div>
      )}
      {children}
    </div>
  </section>
  );
};

export const Grid = ({ children }) => <div className="cwl-grid">{children}</div>;

export const Card = ({ n, title, logos = [], children }) => (
  <div className="cwl-card">
    {logos.length > 0 && (
      <div className="cwl-card-logos">
        {logos.map((l) => (
          <img key={l.src} src={l.src} alt={l.alt || ""} loading="lazy" />
        ))}
      </div>
    )}
    {n && <span className="cwl-card-n">{String(n).padStart(2, "0")}</span>}
    <h3 className="cwl-card-title">{title}</h3>
    <div className="cwl-card-text">{children}</div>
  </div>
);

export const Band = ({ title, children }) => (
  <div className="cwl-band">
    {title && <h2 className="cwl-h2 cwl-band-title">{title}</h2>}
    {children}
  </div>
);

export const Steps = ({ children }) => <ol className="cwl-steps">{children}</ol>;

export const Step = ({ n, title, children }) => (
  <li className="cwl-step">
    <span className="cwl-step-n">{n}</span>
    <div>
      <h3 className="cwl-step-title">{title}</h3>
      <div className="cwl-step-text">{children}</div>
    </div>
  </li>
);
