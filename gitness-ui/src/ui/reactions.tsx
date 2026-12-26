import { FiSmile } from "react-icons/fi";
import { t } from "../i18n";
import type { Me } from "../lib/access";
import { api } from "../lib/api";
import { emojiOf, emojis } from "../lib/emoji";
import { useApi } from "../lib/useApi";
import type { AwardEmoji, UserSummary, With } from "../types";
import { Dropdown } from "./controls";
import { attempt } from "./toast";

export type Award = With<AwardEmoji, { user: UserSummary | null }>;

const choices = Object.keys(emojis).filter((name) => /^[a-z]/.test(name));

/** The reactions to a text, by emoji. `list`: the award_emoji of the API; `path`: their route. */
export function Reactions({ path, list, reload, user }: { path: string; list: Award[]; reload: () => unknown; user: Me }) {
  const groups = Map.groupBy(list, (a) => a.name);
  if (!user && !groups.size) return null;
  const toggle = (name: string) => attempt(async () => {
    const mine = groups.get(name)?.find((a) => a.user?.id === user!.id);
    await (mine ? api.del(`${path}/${mine.id}`) : api.post(path, { name }));
    await reload();
  });
  return (
    <div className="reactions">
      {[...groups].map(([name, awards]) => (
        <button key={name} type="button" disabled={!user} aria-pressed={awards.some((a) => a.user?.id === user?.id)} aria-label={`${name}: ${awards.length}`}
          title={`${awards.map((a) => a.user?.name).join(", ")} · :${name}:`} onClick={() => toggle(name)}>{emojiOf(name)} {awards.length}</button>
      ))}
      {user && (
        <Dropdown small kind="ghost" caret={false} icon={FiSmile} title={t("Add a reaction")}>
          <div className="emoji-grid">{choices.map((name) => <button key={name} type="button" title={name} aria-label={name} onClick={() => toggle(name)}>{emojis[name]}</button>)}</div>
        </Dropdown>
      )}
    </div>
  );
}

/** Those of an issue or of a merge request. */
export function ItemReactions({ path, user }: { path: string; user: Me }) {
  const awards = useApi<Award[]>(`${path}/award_emoji`, { per_page: 100 });
  return awards.data ? <Reactions path={`${path}/award_emoji`} list={awards.data} reload={awards.reload} user={user} /> : null;
}
