import { useState } from "react";
import type { ReactNode } from "react";
import type { IconType } from "react-icons";
import { BsMicrosoftTeams } from "react-icons/bs";
import { FaDiscord, FaSlack } from "react-icons/fa";
import { FiMessageSquare } from "react-icons/fi";
import { SiGooglechat, SiMattermost, SiWebex } from "react-icons/si";
import { t } from "../i18n";
import { MAINTAINER } from "../lib/access";
import { api } from "../lib/api";
import { usePage } from "../lib/page";
import { useApi } from "../lib/useApi";
import type { ProjectPage } from "../routes";
import type { Integration } from "../types";
import { Badge, Card, Loaded, PageHead } from "../ui/bits";
import { Action, Button, Modal } from "../ui/controls";
import { Form } from "../ui/form";
import { toast } from "../ui/toast";
import { Denied } from "./settings";

type EventName = Extract<keyof Integration, `${string}_events`>;
const events = (): [EventName, string][] => [
  ["push_events", t("Push")], ["tag_push_events", t("New or deleted tag")], ["issues_events", t("Issue")], ["confidential_issues_events", t("Confidential issue")],
  ["merge_requests_events", t("Merge request")], ["note_events", t("New comment")], ["confidential_note_events", t("Internal note or comment on a confidential issue")], ["pipeline_events", t("Pipeline")],
  ["bump_events", t("GitOps bump")], ["mirror_events", t("Mirror")],
];

const icons: Record<string, IconType> = { discord: FaDiscord, slack: FaSlack, mattermost: SiMattermost, "microsoft-teams": BsMicrosoftTeams, "hangouts-chat": SiGooglechat, "webex-teams": SiWebex };
const examples: Record<string, string> = { discord: "https://discord.com/api/webhooks/…", slack: "https://hooks.slack.com/services/…" };

interface ChatsProps {
  path: string;
  write: string;
  sub: ReactNode;
  instance?: boolean;
}

// path has the list, write has the changes of a chat.
function Chats({ path, write, sub, instance }: ChatsProps) {
  const chats = useApi<Integration[]>(path);
  const [editing, setEditing] = useState<Integration | null>(null);
  const own = editing?.active && !editing.inherited;
  const save = async ({ webhook, ...form }: { webhook?: string }) => {
    await api.put(`${write}/${editing!.slug}`, { ...form, ...(webhook && { webhook }) });
    setEditing(null);
    toast.ok(own ? t("Changes successfully saved") : t("Notifications successfully turned on"));
    chats.reload();
  };
  return (
    <>
      <PageHead title={t("Integrations")} />
      <Loaded from={chats}>
        {(list) => (
          <Card title={t("Chats")} sub={sub} flush>
            <ul className="rows">
              {list.map((c) => {
                const Icon = icons[c.slug] || FiMessageSquare;
                return (
                  <li className="row" key={c.slug}>
                    <Icon size={20} aria-hidden />
                    <div className="grow">
                      <div className="row-title"><strong>{c.title}</strong>{c.active && <Badge kind="success">{t("Enabled")}</Badge>}{c.inherited && <Badge>{t("Inherited")}</Badge>}</div>
                      {c.active && <p className="muted">{events().filter(([k]) => c[k]).map(([, label]) => label).join(", ")}</p>}
                    </div>
                    <div className="actions">
                      {c.active && <Action small done={t("Message successfully sent")} run={() => api.post(`${path}/${c.slug}/test`)}>{t("Test")}</Action>}
                      <Button small onClick={() => setEditing(c)}>{c.active && !c.inherited ? t("Edit") : t("Set up")}</Button>
                      {!instance && !c.inherited && c.default_exists && <Action small run={async () => { await api.put(`${write}/${c.slug}`, { use_inherited_settings: true }); chats.reload(); }}>{t("Use the inherited settings")}</Action>}
                      {c.active && <Action small confirm={t("{name} isn't told anything anymore, and the address of its webhook is forgotten.", { name: c.title })} done={t("Notifications successfully turned off")} run={async () => { await api.del(`${write}/${c.slug}`); chats.reload(); }}>{t("Turn off")}</Action>}
                    </div>
                  </li>
                );
              })}
            </ul>
          </Card>
        )}
      </Loaded>
      {editing && (
        <Modal title={editing.title} onClose={() => setEditing(null)}>
          <Form submit={own ? t("Save changes") : t("Turn on")} onCancel={() => setEditing(null)} onSubmit={save} values={Object.fromEntries(events().map(([k]) => [k, editing[k]]))}
            fields={[
              { name: "webhook", label: t("Webhook"), type: "url", required: !own, autoComplete: "off", placeholder: examples[editing.slug] || "https://…",
                hint: own ? t("It's a secret, so it isn't shown. Leave it empty to keep it.") : t("The address {name} gives when you add an incoming webhook to a channel.", { name: editing.title }) },
              ...events().map(([k, label]) => ({ name: k, label, type: "checkbox" })),
            ]} />
        </Modal>
      )}
    </>
  );
}

export function Integrations({ scope, name, level }: ProjectPage) {
  usePage([t("Integrations"), name], { crumbs: [[t("Settings")], [t("Integrations")]] });
  if (level < MAINTAINER) return <Denied />;
  return <Chats path={`/v1${scope}/integrations`} write={`${scope}/integrations`} sub={t("They are told what happens in the project.")} />;
}

export function InstanceIntegrations() {
  usePage([t("Integrations"), t("Admin area")], { crumbs: [[t("Admin area"), "/admin"], [t("Integrations")]] });
  return <Chats instance path="/v1/admin/integrations" write="/v1/admin/integrations"
    sub={t("They get the notices of the instance: sign-ins, accounts, errors, bans, tokens consumed by the AI… The projects without their own settings also tell them the checked events.")} />;
}
