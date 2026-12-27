import { Fragment, useId, useState } from "react";
import type { FormEvent, InputHTMLAttributes, ReactNode, TextareaHTMLAttributes } from "react";
import type { IconType } from "react-icons";
import { t } from "../i18n";
import { Button, Select } from "./controls";
import type { Choice, Option } from "./controls";
import { doneText } from "./done";
import { attempt } from "./toast";

/** What a field gives to the control it's made of. */
export interface FieldControl {
  id: string;
  name?: string;
  required?: boolean;
  value: any;
  "aria-describedby"?: string;
  onChange: (e: { target: { value: string } }) => void;
}
type InputProps = Omit<InputHTMLAttributes<HTMLInputElement>, "value" | "onChange" | "children" | "type" | "name" | "prefix">;
/** How a field looks. The other attributes go to its control. */
export interface FieldLook extends InputProps {
  name?: string;
  label?: ReactNode;
  /** Any type of <input>, or textarea, select, checkbox, switch, radio, check-list. */
  type?: string;
  options?: readonly Option<any>[];
  hint?: ReactNode;
  children?: (control: FieldControl) => ReactNode;
  /** Of a textarea. */
  rows?: number;
  /** Of a select. */
  search?: boolean;
  free?: boolean;
  icon?: IconType;
  heading?: ReactNode;
}
export interface FieldProps extends FieldLook {
  // The type of the value depends on the type of the field: a text, a boolean, a choice or a list of choices.
  value?: any;
  onChange: (value: any) => void;
}

/**
 * A field. type: any type of <input>, or textarea, select, checkbox, switch, radio, check-list.
 * options: [[value, label, hint]].
 */
export function Field({ name, label, type = "text", value, onChange, options = [], hint, required, className = "", children, rows = 4, search, free, icon, heading, ...rest }: FieldProps) {
  const id = useId();
  const hintId = hint ? `${id}-hint` : undefined;
  const text = hint && <small id={hintId}>{hint}</small>;
  if (type === "checkbox" || type === "switch")
    return (
      <div className={`field check ${className}`}>
        <input id={id} type="checkbox" role={type === "switch" ? "switch" : undefined} name={name} checked={!!value} onChange={(e) => onChange(e.target.checked)} aria-describedby={hintId} {...rest} />
        <div><label htmlFor={id}>{label}</label>{text}</div>
      </div>
    );
  if (type === "radio" || type === "check-list") {
    const many = type === "check-list";
    const picked: Choice[] = many ? value || [] : [value];
    return (
      <fieldset className={`field ${className}`}>
        <legend>{label}</legend>
        {text}
        {options.map(([v, l, h]) => (
          <div className="check" key={String(v)}>
            <input id={`${id}-${v}`} type={many ? "checkbox" : "radio"} name={name || id} checked={picked.includes(v)}
              onChange={() => onChange(many ? (picked.includes(v) ? picked.filter((x) => x !== v) : [...picked, v]) : v)} />
            <div><label htmlFor={`${id}-${v}`}>{l}</label>{h && <small>{h}</small>}</div>
          </div>
        ))}
      </fieldset>
    );
  }
  const common: FieldControl & InputProps = { id, name, required, value: value ?? "", "aria-describedby": hintId, onChange: (e) => onChange(e.target.value), ...rest };
  return (
    <div className={`field ${className}`}>
      <label htmlFor={id}>{label}{required && <span className="required" aria-hidden> *</span>}</label>
      {children ? children(common) : type === "textarea" ? <textarea rows={rows} dir="auto" {...(common as TextareaHTMLAttributes<HTMLTextAreaElement>)} />
        : type === "select" ? <Select {...(common as object)} id={id} name={name} required={required} value={value ?? ""} search={search} free={free} icon={icon} heading={heading} options={options} onChange={onChange} />
        : <input type={type} {...common} />}
      {text}
    </div>
  );
}

type Values = object;
type SetValue = (name: string, value: unknown) => void;
/** A field of a form, or something else between two fields. */
export interface FormField<V extends Values = any> extends FieldLook {
  name: string;
  render?: () => ReactNode;
  onChange?: (value: any, set: SetValue, form: V) => void;
}
type Fields<V extends Values> = readonly (FormField<V> | false | null | undefined | "")[];
interface FormProps<V extends Values> {
  fields: Fields<V> | ((form: V, set: SetValue) => Fields<V>);
  values?: Partial<V>;
  submit?: string | ((form: V) => string);
  onSubmit: (form: V, reset: () => void) => unknown;
  onCancel?: () => void;
  danger?: boolean;
  inline?: boolean;
  quiet?: boolean;
  done?: string;
  children?: ReactNode;
}

/**
 * A whole form from its description: fields = [{name, label, type, …}], a function of the values when
 * some depend on others. {name, render} puts something else between two fields. onSubmit may throw: a toast shows its message.
 * The type of the values is the one which onSubmit receives: a field which was never written isn't there.
 * submit, the label of the button, may be a function of the values too.
 * A green toast tells what was done, unless quiet: `done`, or a sentence from the label of the button.
 */
export function Form<V extends Values = Record<string, any>>({ fields, values = {}, submit = t("Save changes"), onSubmit, onCancel, danger, children, inline, quiet, done }: FormProps<V>) {
  const [form, setForm] = useState(values as V);
  const [busy, setBusy] = useState(false);
  const set: SetValue = (name, value) => setForm((f) => ({ ...f, [name]: value }));
  const list = (typeof fields === "function" ? fields(form, set) : fields).filter((x) => !!x);
  const label = typeof submit === "function" ? submit(form) : submit;
  const go = async (e: FormEvent) => {
    e.preventDefault();
    e.stopPropagation();
    setBusy(true);
    await attempt(() => onSubmit(form, () => setForm(values as V)), quiet ? "" : done ?? doneText(label));
    setBusy(false);
  };
  return (
    <form onSubmit={go} className={inline ? "form-inline" : "form"}>
      {list.map(({ onChange, render, ...f }) => render ? <Fragment key={f.name}>{render()}</Fragment> : <Field key={f.name} {...f} value={form[f.name as keyof V]} onChange={(v) => { set(f.name, v); onChange?.(v, set, form); }} />)}
      {children}
      <div className="actions">
        <Button type="submit" kind={danger ? "danger" : "confirm"} busy={busy}>{label}</Button>
        {onCancel && <Button onClick={onCancel}>{t("Cancel")}</Button>}
      </div>
    </form>
  );
}

export const repositoryOptions = (): Option[] => [
  ["git", "Git", t("The usual one: clone, commit, push, from any git client.")],
  ["scion", "Scion", t("Each change keeps its identity through its revisions, and is sent without a branch, with the scion client of the gitness CLI. Git can clone it, but not push to it.")],
];

export const visibilityOptions = (): Option[] => [
  ["private", t("Private"), t("Only its members can see it.")],
  ["internal", t("Internal"), t("Any signed-in user can see it.")],
  ["public", t("Public"), t("Anyone can see it, without an account.")],
];
