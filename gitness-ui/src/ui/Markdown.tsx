import { lazy, Suspense } from "react";
import type { MarkdownContext } from "../lib/markdown";
import { Skeleton } from "./bits";

// The parser and the highlighter are only loaded with the first text to show.
const Rendered = lazy(() => import("./MarkdownBody"));

export const Markdown = ({ text, context }: { text?: string | null; context?: MarkdownContext }) =>
  text ? (
    <Suspense fallback={<Skeleton lines={3} />}>
      <Rendered text={text} context={context} />
    </Suspense>
  ) : null;

/** The first line of a Markdown text, for a list. The text itself is shown while the parser loads. */
export const MarkdownLine = ({ text, project }: { text?: string | null; project?: string }) => (
  <Suspense fallback={text}>
    <Rendered text={text} context={{ project, line: true }} />
  </Suspense>
);
