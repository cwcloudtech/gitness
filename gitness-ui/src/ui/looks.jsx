import { t } from "../i18n";

export const accents = () => ({ default: t("Default"), indigo: t("Indigo"), blue: t("Blue"), green: t("Green"), red: t("Red"), gray: t("Gray") });
export const codes = () => ({ white: t("Light"), dark: t("Dark"), "solarized-light": "Solarized Light", "solarized-dark": "Solarized Dark", monokai: "Monokai", dracula: "Dracula", none: t("None") });

/** Choices shown with what they look like. */
export const Looks = ({ label, name, names, value, onChange, preview }) => (
  <fieldset className="field">
    <legend>{label}</legend>
    <div className="looks">
      {Object.entries(names).map(([key, text]) => (
        <label key={key}>
          {preview(key)}
          <span><input type="radio" name={name} checked={value === key} onChange={() => onChange(key)} /> {text}</span>
        </label>
      ))}
    </div>
  </fieldset>
);

export const ThemePreview = (accent) => <span className="look-theme" data-accent={accent} aria-hidden><i /><b /></span>;
export const CodePreview = (code) => (
  <span className="look-code" data-code={code} aria-hidden>
    <span className="hljs-comment"># hello.rb</span>{"\n"}
    <span className="hljs-keyword">def</span> <span className="hljs-title">hello</span>(<span className="hljs-params">name</span>){"\n"}
    {"  puts "}<span className="hljs-string">"Hi"</span> * <span className="hljs-number">3</span>{"\n"}
    <span className="hljs-keyword">end</span>
  </span>
);
