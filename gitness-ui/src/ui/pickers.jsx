import { useEffect, useMemo, useState } from "react";
import { FiSearch } from "react-icons/fi";
import { t } from "../i18n";
import { useApi } from "../lib/useApi";
import { Avatar, Label } from "./bits";
import { Dropdown, MenuItem } from "./controls";
import { useErrorToast } from "./toast";

export const useDebounced = (value, delay = 250) => {
  const [slow, setSlow] = useState(value);
  useEffect(() => {
    const timer = setTimeout(setSlow, delay, value);
    return () => clearTimeout(timer);
  }, [value, delay]);
  return slow;
};

export const SearchBox = ({ value, onChange, placeholder = t("Search"), ...rest }) => (
  <div className="search">
    <FiSearch aria-hidden />
    <input type="search" value={value} onChange={(e) => onChange(e.target.value)} placeholder={placeholder} aria-label={placeholder} {...rest} />
  </div>
);

/** A search box which tells its text once the typing stops. */
export function FilterBox({ value = "", onChange, ...rest }) {
  const [text, setText] = useState(value);
  const slow = useDebounced(text, 350);
  useEffect(() => {
    if (slow !== value) onChange(slow);
    // Only when the typed text settles: `value` follows it.
  }, [slow]);
  return <SearchBox value={text} onChange={setText} {...rest} />;
}

/** A menu with a search, over a list read from the API when it opens. */
function Choices({ path, params, searchable = "search", local, render, value, onPick, extra, close, many, keyOf = (x) => x.id, textOf = (x) => x.name }) {
  const [text, setText] = useState("");
  const search = useDebounced(text);
  const list = useApi(path, { per_page: 50, ...params, ...(local ? {} : { [searchable]: search }) });
  const shown = useMemo(() => (list.data || []).filter((x) => !local || textOf(x).toLowerCase().includes(text.toLowerCase())), [list.data, local, text, textOf]);
  useErrorToast(list.error);
  const pick = (x) => {
    onPick(x);
    if (!many) close();
  };
  return (
    <>
      <SearchBox value={text} onChange={setText} autoFocus />
      <div className="choices">
        {!text && extra?.map(([x, label]) => <MenuItem key={label} onClick={() => pick(x)}>{label}</MenuItem>)}
        {shown.map((x) => <MenuItem key={keyOf(x)} active={value?.includes(keyOf(x))} aria-pressed={!!value?.includes(keyOf(x))} onClick={() => pick(x)}>{render(x)}</MenuItem>)}
        {!list.loading && !shown.length && <p className="muted pad">{list.error ? t("This can't be shown") : t("Nothing found")}</p>}
        {list.loading && <p className="muted pad">{t("Loading")}…</p>}
      </div>
    </>
  );
}

export const Picker = ({ label, title, icon, align, small, className, ...choices }) => (
  <Dropdown label={label} title={title} icon={icon} align={align} small={small} className={className} panelClass="panel-pick">
    {(close) => <Choices {...choices} close={close} />}
  </Dropdown>
);

const person = (u) => <span className="user-link"><Avatar of={u} size={20} /> {u.name} <span className="muted">@{u.username}</span></span>;

/** scope: "/projects/1" for its members, nothing for everyone. */
export const UserPicker = ({ scope, ...rest }) => (
  <Picker path={scope ? `${scope}/${scope.startsWith("/groups") ? "members/all" : "users"}` : "/users"} searchable={scope?.startsWith("/groups") ? "query" : "search"} render={person} {...rest} />
);

export const LabelPicker = ({ scope, value, ...rest }) => (
  <Picker path={`${scope}/labels`} params={{ per_page: 100 }} local many keyOf={(l) => l.name} value={value} render={(l) => <Label label={l} />} {...rest} />
);

export const MilestonePicker = ({ scope, ...rest }) => <Picker path={`${scope}/milestones`} params={{ state: "active", include_ancestors: true }} textOf={(m) => m.title} render={(m) => m.title} {...rest} />;

export const RefPicker = ({ project, value, tags = true, onPick, ...rest }) => {
  const [kind, setKind] = useState("branches");
  return (
    <Dropdown label={value} title={t("Switch branch or tag")} panelClass="panel-pick" className="ref-picker" {...rest}>
      {(close) => (
        <>
          {tags && (
            <div className="segmented">
              {[["branches", t("Branches")], ["tags", t("Tags")]].map(([k, l]) => <button key={k} type="button" aria-pressed={kind === k} onClick={() => setKind(k)}>{l}</button>)}
            </div>
          )}
          <Choices key={kind} path={`/projects/${project.id}/repository/${kind}`} keyOf={(b) => b.name} value={[value]} render={(b) => <span className="mono">{b.name}</span>} onPick={(b) => onPick(b.name, kind)} close={close} />
        </>
      )}
    </Dropdown>
  );
};
