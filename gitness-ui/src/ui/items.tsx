import { useState } from "react";
import type { ReactNode } from "react";
import { FiX } from "react-icons/fi";
import { t } from "../i18n";
import { usePaged, useQuery } from "../lib/useApi";
import type { SetQuery } from "../lib/useApi";
import { Badge, Empty, Label, Loaded, Pager } from "./bits";
import { Button, Select, Tabs } from "./controls";
import { ItemRow } from "./lists";
import type { Item, ItemKind } from "./lists";
import { FilterBox, LabelPicker, MilestonePicker, UserPicker } from "./pickers";

type Sort = [name: string, label: string, order_by: string, sort: "asc" | "desc"];
const sorts = (kind: ItemKind): Sort[] => [
  ["created_date", t("Created date"), "created_at", "desc"],
  ["updated_desc", t("Updated date"), "updated_at", "desc"],
  ["created_asc", t("Oldest first"), "created_at", "asc"],
  ["priority", t("Priority"), "priority", "asc"],
  ...((kind === "issues" ? [["due_date", t("Due date"), "due_date", "asc"], ["relative_position", t("Manual"), "relative_position", "asc"]] : [["merged_at", t("Merged date"), "merged_at", "desc"]]) as Sort[]),
];

/** What the address asks, with GitLab's names (?label_name[]=bug&assignee_username=me), as parameters of the API. */
export const filtersOf = (query: URLSearchParams, kind: ItemKind) => {
  const [, , order_by, sort] = sorts(kind).find(([k]) => k === query.get("sort")) || sorts(kind)[0];
  return {
    state: query.get("state") || "opened",
    search: query.get("search"),
    labels: query.getAll("label_name[]").join(","),
    author_username: query.get("author_username"),
    assignee_username: query.get("assignee_username"),
    reviewer_username: query.get("reviewer_username"),
    milestone: query.get("milestone_title"),
    order_by,
    sort,
  };
};

interface FiltersProps {
  scope: string;
  kind: ItemKind;
  query: URLSearchParams;
  setQuery: SetQuery;
  sortable?: boolean;
}

export function Filters({ scope, kind, query, setQuery, sortable = true }: FiltersProps) {
  const labels = query.getAll("label_name[]");
  const people = [["author_username", t("Author")], ["assignee_username", t("Assignee")], ...(kind === "merge_requests" ? [["reviewer_username", t("Reviewer")]] : [])];
  const milestone = query.get("milestone_title");
  const any = labels.length || milestone || people.some(([k]) => query.get(k));
  const toggle = (name: string) => setQuery({ "label_name[]": labels.includes(name) ? labels.filter((l) => l !== name) : [...labels, name] });
  return (
    <>
      <div className="filters">
        <FilterBox value={query.get("search") || ""} onChange={(search) => setQuery({ search })} placeholder={t("Search or filter results…")} />
        <LabelPicker scope={scope} label={t("Label")} value={labels} onPick={(l) => toggle(l.name)} />
        {people.map(([key, label]) => <UserPicker key={key} scope={scope} label={label} onPick={(u) => setQuery({ [key]: u.username })} />)}
        <MilestonePicker scope={scope} label={t("Milestone")} onPick={(m) => setQuery({ milestone_title: m.title })} extra={[[{ title: "None" }, t("No milestone")]]} />
        {sortable && <Select aria-label={t("Sort by")} prefix={t("Sort by")} value={query.get("sort") || "created_date"} onChange={(sort) => setQuery({ sort })} options={sorts(kind).map(([k, l]) => [k, l])} />}
      </div>
      {any ? (
        <div className="badges picked-filters">
          {labels.map((l) => <Label key={l} label={l} onRemove={() => toggle(l)} />)}
          {[...people, ["milestone_title", t("Milestone")]].filter(([k]) => query.get(k)).map(([k, l]) => <Badge key={k}>{l}: {query.get(k)} <button type="button" className="icon-btn" onClick={() => setQuery({ [k]: "" })} aria-label={t("Remove {name}", { name: l })}><FiX /></button></Badge>)}
          <Button small kind="ghost" onClick={() => setQuery({ "label_name[]": [], milestone_title: "", ...Object.fromEntries(people.map(([k]) => [k, ""])) })}>{t("Clear")}</Button>
        </div>
      ) : null}
    </>
  );
}

interface ItemListProps {
  scope: string;
  kind: ItemKind;
  /** Its path, for the list of a project. */
  project?: string;
  empty?: ReactNode;
  bulk?: ((ids: number[], done: () => void) => ReactNode) | false;
}

/** The issues or the merge requests of a project or of a group. `bulk`: closing or labelling several at once. */
export function ItemList({ scope, kind, project, empty, bulk }: ItemListProps) {
  const [query, setQuery] = useQuery();
  const params = filtersOf(query, kind);
  const list = usePaged<Item[]>(`${scope}/${kind}`, { ...params, with_labels_details: true });
  const [picked, setPicked] = useState<number[]>([]);
  const states = [["opened", t("Open")], ...(kind === "merge_requests" ? [["merged", t("Merged")]] : []), ["closed", t("Closed")], ["all", t("All")]];
  const ids = picked.filter((iid) => list.data?.some((x) => x.iid === iid));
  return (
    <>
      <Tabs label={t("State")} items={states.map(([k, label]) => ({ label, active: params.state === k, count: params.state === k ? list.page?.total : undefined, onClick: () => setQuery({ state: k }) }))} />
      <Filters scope={scope} kind={kind} query={query} setQuery={setQuery} />
      {bulk && ids.length > 0 && <div className="bulk">{bulk(ids, () => { setPicked([]); list.reload(); })}</div>}
      <Loaded from={list} empty={[...query.keys()].length ? <Empty title={t("No results found")}>{t("Change or remove the filters.")}</Empty> : empty}>
        {(items) => (
          <ul className="rows">
            {items.map((x) => (
              <ItemRow key={x.id} item={x} kind={kind} project={project}>
                {bulk && <input type="checkbox" aria-label={t("Select {name}", { name: x.title })} checked={picked.includes(x.iid)} onChange={() => setPicked(picked.includes(x.iid) ? picked.filter((i) => i !== x.iid) : [...picked, x.iid])} />}
              </ItemRow>
            ))}
          </ul>
        )}
      </Loaded>
      <Pager page={list.page} />
    </>
  );
}
