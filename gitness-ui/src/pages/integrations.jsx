import { FaDiscord } from "react-icons/fa";
import { t } from "../i18n";
import { MAINTAINER } from "../lib/access";
import { api } from "../lib/api";
import { usePage } from "../lib/page";
import { useApi } from "../lib/useApi";
import { Badge, Card, Failure, PageHead, Skeleton } from "../ui/bits";
import { Action } from "../ui/controls";
import { Form } from "../ui/form";
import { toast } from "../ui/toast";
import { Denied } from "./settings";

const events = () => [
  ["push_events", t("Push")], ["tag_push_events", t("New or deleted tag")], ["issues_events", t("Issue")], ["confidential_issues_events", t("Confidential issue")],
  ["merge_requests_events", t("Merge request")], ["note_events", t("Comment")], ["confidential_note_events", t("Internal note or comment on a confidential issue")], ["pipeline_events", t("Pipeline")],
];

export function Integrations({ scope, name, level }) {
  usePage([t("Integrations"), name], { crumbs: [[t("Settings")], [t("Integrations")]] });
  const path = `${scope}/integrations/discord`;
  const discord = useApi(level >= MAINTAINER && path);
  if (level < MAINTAINER) return <Denied />;
  // The integration doesn't exist until it's turned on.
  const off = discord.error?.status === 404;
  if (discord.error && !off) return <Failure error={discord.error} retry={discord.reload} />;
  if (!discord.data && !off) return <Skeleton />;
  const on = !off && discord.data.active;
  return (
    <>
      <PageHead title={t("Integrations")} />
      <Card title={<><FaDiscord aria-hidden /> Discord</>} sub={t("Tells a Discord channel what happens in the project.")}
        actions={<><Badge kind={on ? "success" : "neutral"}>{on ? t("Active") : t("Inactive")}</Badge>{on && <Action small confirm={t("The channel isn't told anything anymore, and the address of its webhook is forgotten.")} run={async () => { await api.del(path); discord.reload(); }}>{t("Turn off")}</Action>}</>}>
        <Form key={String(on)} submit={on ? t("Save changes") : t("Turn on")} values={Object.fromEntries(events().map(([k]) => [k, on ? discord.data[k] : true]))}
          onSubmit={async ({ webhook, ...form }) => { await api.put(path, { ...form, ...(webhook && { webhook }) }); discord.reload(); toast.ok(t("Saved")); }}
          fields={[
            { name: "webhook", label: t("Webhook"), type: "url", required: !on, autoComplete: "off", placeholder: "https://discord.com/api/webhooks/…", hint: on ? t("It's a secret, so it isn't shown. Leave it empty to keep it.") : t("In Discord: the settings of the channel, Integrations, Webhooks.") },
            ...events().map(([k, label]) => ({ name: k, label, type: "checkbox" })),
          ]} />
      </Card>
    </>
  );
}
