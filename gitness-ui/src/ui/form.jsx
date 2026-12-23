import { useId, useState } from "react";
import { t } from "../i18n";
import { Alert } from "./bits";
import { Button } from "./controls";

/**
 * A field. type: any type of <input>, or textarea, select, checkbox, radio, check-list.
 * options: [[value, label, hint]].
 */
export function Field({ name, label, type = "text", value, onChange, options = [], hint, required, className = "", children, ...rest }) {
  const id = useId();
  const hintId = hint ? `${id}-hint` : undefined;
  const text = hint && <small id={hintId}>{hint}</small>;
  if (type === "checkbox")
    return (
      <div className={`field check ${className}`}>
        <input id={id} type="checkbox" name={name} checked={!!value} onChange={(e) => onChange(e.target.checked)} aria-describedby={hintId} {...rest} />
        <div><label htmlFor={id}>{label}</label>{text}</div>
      </div>
    );
  if (type === "radio" || type === "check-list") {
    const many = type === "check-list";
    const picked = many ? value || [] : value;
    return (
      <fieldset className={`field ${className}`}>
        <legend>{label}</legend>
        {text}
        {options.map(([v, l, h]) => (
          <div className="check" key={v}>
            <input id={`${id}-${v}`} type={many ? "checkbox" : "radio"} name={name || id} checked={many ? picked.includes(v) : picked === v}
              onChange={() => onChange(many ? (picked.includes(v) ? picked.filter((x) => x !== v) : [...picked, v]) : v)} />
            <div><label htmlFor={`${id}-${v}`}>{l}</label>{h && <small>{h}</small>}</div>
          </div>
        ))}
      </fieldset>
    );
  }
  const common = { id, name, required, value: value ?? "", "aria-describedby": hintId, onChange: (e) => onChange(e.target.value), ...rest };
  return (
    <div className={`field ${className}`}>
      <label htmlFor={id}>{label}{required && <span className="required" aria-hidden> *</span>}</label>
      {children ? children(common) : type === "textarea" ? <textarea rows={4} {...common} />
        : type === "select" ? <select {...common}>{options.map(([v, l]) => <option key={v} value={v}>{l}</option>)}</select>
        : <input type={type} {...common} />}
      {text}
    </div>
  );
}

/**
 * A whole form from its description: fields = [{name, label, type, …}], a function of the values when
 * some depend on others. onSubmit may throw: its message is shown above the button.
 */
export function Form({ fields, values = {}, submit = t("Save changes"), onSubmit, onCancel, danger, children, inline }) {
  const [form, setForm] = useState(values);
  const [error, setError] = useState("");
  const [busy, setBusy] = useState(false);
  const set = (name, value) => setForm((f) => ({ ...f, [name]: value }));
  const list = (typeof fields === "function" ? fields(form, set) : fields).filter(Boolean);
  const go = async (e) => {
    e.preventDefault();
    e.stopPropagation();
    setBusy(true);
    setError("");
    try {
      await onSubmit(form, () => setForm(values));
    } catch (x) {
      setError(x.message);
    }
    setBusy(false);
  };
  return (
    <form onSubmit={go} className={inline ? "form-inline" : "form"}>
      {list.map(({ onChange, ...f }) => <Field key={f.name} {...f} value={form[f.name]} onChange={(v) => { set(f.name, v); onChange?.(v, set, form); }} />)}
      {children}
      {error && <Alert kind="danger">{error}</Alert>}
      <div className="actions">
        <Button type="submit" kind={danger ? "danger" : "confirm"} busy={busy}>{submit}</Button>
        {onCancel && <Button onClick={onCancel}>{t("Cancel")}</Button>}
      </div>
    </form>
  );
}

export const visibilityOptions = () => [
  ["private", t("Private"), t("Only its members can see it.")],
  ["internal", t("Internal"), t("Any signed-in user can see it.")],
  ["public", t("Public"), t("Anyone can see it, without an account.")],
];
