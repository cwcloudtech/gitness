import { Fragment, useId, useState } from "react";
import { t } from "../i18n";
import { Button, Select } from "./controls";
import { doneText } from "./done";
import { attempt } from "./toast";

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
      {children ? children(common) : type === "textarea" ? <textarea rows={4} dir="auto" {...common} />
        : type === "select" ? <Select {...common} options={options} onChange={onChange} />
        : <input type={type} {...common} />}
      {text}
    </div>
  );
}

/**
 * A whole form from its description: fields = [{name, label, type, …}], a function of the values when
 * some depend on others. {name, render} puts something else between two fields. onSubmit may throw: a toast shows its message.
 * submit, the label of the button, may be a function of the values too.
 * A green toast tells what was done, unless quiet: `done`, or a sentence from the label of the button.
 */
export function Form({ fields, values = {}, submit = t("Save changes"), onSubmit, onCancel, danger, children, inline, quiet, done }) {
  const [form, setForm] = useState(values);
  const [busy, setBusy] = useState(false);
  const set = (name, value) => setForm((f) => ({ ...f, [name]: value }));
  const list = (typeof fields === "function" ? fields(form, set) : fields).filter(Boolean);
  const label = typeof submit === "function" ? submit(form) : submit;
  const go = async (e) => {
    e.preventDefault();
    e.stopPropagation();
    setBusy(true);
    await attempt(() => onSubmit(form, () => setForm(values)), quiet ? "" : done ?? doneText(label));
    setBusy(false);
  };
  return (
    <form onSubmit={go} className={inline ? "form-inline" : "form"}>
      {list.map(({ onChange, render, ...f }) => render ? <Fragment key={f.name}>{render()}</Fragment> : <Field key={f.name} {...f} value={form[f.name]} onChange={(v) => { set(f.name, v); onChange?.(v, set, form); }} />)}
      {children}
      <div className="actions">
        <Button type="submit" kind={danger ? "danger" : "confirm"} busy={busy}>{label}</Button>
        {onCancel && <Button onClick={onCancel}>{t("Cancel")}</Button>}
      </div>
    </form>
  );
}

export const repositoryOptions = () => [
  ["git", "Git", t("The usual one: clone, commit, push, from any git client.")],
  ["scion", "Scion", t("Each change keeps its identity through its revisions, and is sent without a branch, with the scion client of the gitness CLI. Git can clone it, but not push to it.")],
];

export const visibilityOptions = () => [
  ["private", t("Private"), t("Only its members can see it.")],
  ["internal", t("Internal"), t("Any signed-in user can see it.")],
  ["public", t("Public"), t("Anyone can see it, without an account.")],
];
