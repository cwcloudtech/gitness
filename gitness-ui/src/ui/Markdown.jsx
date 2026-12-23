import { lazy, Suspense } from "react";
import { Skeleton } from "./bits";

// The parser and the highlighter are only loaded with the first text to show.
const Rendered = lazy(() => import("./MarkdownBody"));

export const Markdown = ({ text, context }) =>
  text ? (
    <Suspense fallback={<Skeleton lines={3} />}>
      <Rendered text={text} context={context} />
    </Suspense>
  ) : null;
