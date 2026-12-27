import { useEffect, useState } from "react";
import type { InputHTMLAttributes, KeyboardEvent, ReactNode } from "react";
import type { IconType } from "react-icons";
import { FiPlus, FiSearch } from "react-icons/fi";
import { t } from "../i18n";
import type { Params } from "../lib/api";
import { useApi } from "../lib/useApi";
import type { Path } from "../lib/useApi";
import type { Branch, Epic, Label as LabelData, Milestone, Project, User } from "../types";
import { Avatar, Label } from "./bits";
import { Dropdown, MenuItem } from "./controls";
import { useErrorToast } from "./toast";

export const useDebounced = <T,>(value: T, delay = 250) => {
  const [slow, setSlow] = useState(value);
  useEffect(() => {
    const timer = setTimeout(setSlow, delay, value);
    return () => clearTimeout(timer);
  }, [value, delay]);
  return slow;
};

interface SearchProps extends Omit<InputHTMLAttributes<HTMLInputElement>, "value" | "onChange"> {
  value?: string;
  onChange: (text: string) => void;
}
export const SearchBox = ({ value, onChange, placeholder = t("Search"), ...rest }: SearchProps) => (
  <div className="search">
    <FiSearch aria-hidden />
    <input type="search" value={value} onChange={(e) => onChange(e.target.value)} placeholder={placeholder} aria-label={placeholder} {...rest} />
  </div>
);

/** A search box which tells its text once the typing stops. */
export function FilterBox({ value = "", onChange, ...rest }: SearchProps) {
  const [text, setText] = useState(value);
  const slow = useDebounced(text, 350);
  useEffect(() => {
    if (slow !== value) onChange(slow);
    // Only when the typed text settles: `value` follows it.
  }, [slow]);
  return <SearchBox value={text} onChange={setText} {...rest} />;
}

type Key = string | number;
interface ChoicesProps<T, Extra> {
  path: Path;
  params?: Params;
  /** The parameter which searches. */
  searchable?: string;
  /** The search is done here, over the names. */
  local?: boolean;
  render: (x: T) => ReactNode;
  /** The keys of what is chosen. */
  value?: (Key | null | undefined)[];
  onPick: (x: T | Extra) => unknown;
  /** Other choices, before the ones of the list. */
  extra?: [x: Extra, label: string][];
  many?: boolean;
  keyOf?: (x: T) => Key;
  textOf?: (x: T) => string;
  /** What a text which isn't in the list would be, when it can be created. */
  create?: (text: string) => T | undefined;
  createText?: (text: string) => string;
}
interface Named {
  id: number;
  name: string;
}

/** A menu with a search, over a list read from the API when it opens. */
function Choices<T, Extra = never>({ path, params, searchable = "search", local, render, value, onPick, extra, close, many, keyOf = (x) => (x as Named).id, textOf = (x) => (x as Named).name, create, createText = (x) => x }: ChoicesProps<T, Extra> & { close: () => void }) {
  const [text, setText] = useState("");
  const search = useDebounced(text);
  const list = useApi<T[]>(path, { per_page: 50, ...params, ...(local ? {} : { [searchable]: search }) });
  // What was chosen may wait to be created: it can still be unchosen.
  const waiting = (create && list.data && value || []).filter((v) => v != null && !list.data!.some((x) => keyOf(x) === v)).flatMap((v) => create!(String(v)) ?? []);
  const shown = [...waiting, ...(list.data || [])].filter((x) => !local || textOf(x).toLowerCase().includes(text.trim().toLowerCase()));
  const typed = text.trim();
  const same = shown.find((x) => textOf(x).toLowerCase() === typed.toLowerCase());
  const fresh = typed && list.data && !same ? create?.(typed) : undefined;
  useErrorToast(list.error);
  const pick = (x: T | Extra) => {
    onPick(x);
    if (!many) close();
  };
  const make = async (x: T) => {
    setText("");
    await onPick(x);
    list.reload();
  };
  // Enter takes the first one, and doesn't send the form around.
  const enter = (e: KeyboardEvent) => {
    if (e.key !== "Enter" || !local) return;
    e.preventDefault();
    const first = same ?? shown[0];
    if (typed && first) pick(first);
    else if (fresh) make(fresh);
  };
  return (
    <>
      <SearchBox value={text} onChange={setText} onKeyDown={enter} autoFocus />
      <div className="choices">
        {!text && extra?.map(([x, label]) => <MenuItem key={label} onClick={() => pick(x)}>{label}</MenuItem>)}
        {shown.map((x) => <MenuItem key={keyOf(x)} active={value?.includes(keyOf(x))} aria-pressed={!!value?.includes(keyOf(x))} onClick={() => pick(x)}>{render(x)}</MenuItem>)}
        {fresh && <MenuItem icon={FiPlus} onClick={() => make(fresh)}>{createText(typed)}</MenuItem>}
        {!list.loading && !shown.length && !fresh && <p className="muted pad">{list.error ? t("This can't be shown") : t("Nothing found")}</p>}
        {list.loading && <p className="muted pad">{t("Loading")}…</p>}
      </div>
    </>
  );
}

interface PickerLook {
  label?: ReactNode;
  title?: string;
  icon?: IconType;
  align?: "left" | "right";
  small?: boolean;
  className?: string;
}
export const Picker = <T, Extra = never>({ label, title, icon, align, small, className, ...choices }: PickerLook & ChoicesProps<T, Extra>) => (
  <Dropdown label={label} title={title} icon={icon} align={align} small={small} className={className} panelClass="panel-pick">
    {(close) => <Choices {...choices} close={close} />}
  </Dropdown>
);

const person = (u: User) => <span className="user-link"><Avatar of={u} size={20} /> {u.name} <span className="muted">@{u.username}</span></span>;

type ScopedProps<T, Extra> = PickerLook & Omit<ChoicesProps<T, Extra>, "path" | "render"> & { scope?: string };

/** scope: "/projects/1" for its members, nothing for everyone. */
export const UserPicker = <Extra = never,>({ scope, ...rest }: ScopedProps<User, Extra>) => (
  <Picker path={scope ? `${scope}/${scope.startsWith("/groups") ? "members/all" : "users"}` : "/users"} searchable={scope?.startsWith("/groups") ? "query" : "search"} render={person} {...rest} />
);

/** creates: a name which isn't in the list is proposed too, and the API creates the label when it's put on something. */
export const LabelPicker = ({ scope, creates, ...rest }: ScopedProps<Partial<LabelData> & Pick<LabelData, "name">, never> & { creates?: boolean }) => (
  <Picker path={`${scope}/labels`} params={{ per_page: 100 }} local many keyOf={(l) => l.name} render={(l) => <Label label={l} />}
    create={creates ? (name) => (name.includes(",") ? undefined : { name }) : undefined} createText={(name) => t("Create the label {name}", { name })} {...rest} />
);

export const MilestonePicker = <Extra = never,>({ scope, ...rest }: ScopedProps<Milestone, Extra>) => <Picker path={`${scope}/milestones`} params={{ state: "active", include_ancestors: true }} textOf={(m) => m.title} render={(m) => m.title} {...rest} />;

/** Chooses an epic among the ones of a group and of the groups above. */
export const EpicPicker = ({ group, value, onPick }: { group: number; value?: number | null; onPick: (id: number) => void }) => (
  <Picker<Epic, { id: 0 }> small align="right" label={t("Edit")} path={`/groups/${group}/epics`} params={{ state: "opened", include_ancestor_groups: true }} value={[value]} extra={value ? [[{ id: 0 }, t("No epic")]] : undefined} render={(x) => <span><span className="muted">{x.references?.full}</span> {x.title}</span>} onPick={(x) => onPick(x.id)} />
);

type RefKind = "branches" | "tags";
interface RefPickerProps extends PickerLook {
  project: Pick<Project, "id">;
  value?: string | null;
  tags?: boolean;
  onPick: (name: string, kind: RefKind) => void;
}
export const RefPicker = ({ project, value, tags = true, onPick, ...rest }: RefPickerProps) => {
  const [kind, setKind] = useState<RefKind>("branches");
  return (
    <Dropdown label={value} title={t("Switch branch or tag")} panelClass="panel-pick" className="ref-picker" {...rest}>
      {(close) => (
        <>
          {tags && (
            <div className="segmented">
              {([["branches", t("Branches")], ["tags", t("Tags")]] as [RefKind, string][]).map(([k, l]) => <button key={k} type="button" aria-pressed={kind === k} onClick={() => setKind(k)}>{l}</button>)}
            </div>
          )}
          <Choices<Pick<Branch, "name">> key={kind} path={`/projects/${project.id}/repository/${kind}`} keyOf={(b) => b.name} value={[value]} render={(b) => <span className="mono">{b.name}</span>} onPick={(b) => onPick(b.name, kind)} close={close} />
        </>
      )}
    </Dropdown>
  );
};
