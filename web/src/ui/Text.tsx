import { Text as BaseText, type JSX } from "nsh";

const VARIANTS = {
  body: "text-sm text-foreground",
  muted: "text-sm text-muted-foreground",
  caption: "text-xs text-muted-foreground",
  label: "text-xs font-medium text-muted-foreground",
  section: "text-sm font-semibold text-foreground",
  brand: "font-mono text-base font-semibold text-primary",
  code: "font-mono text-sm text-foreground",
  codeTitle: "font-mono text-base font-semibold text-foreground",
  codeMuted: "font-mono text-xs text-muted-foreground",
  num: "font-mono text-sm tabular-nums text-foreground",
  numMuted: "font-mono text-sm tabular-nums text-muted-foreground",
  numAccent: "font-mono text-sm font-semibold tabular-nums text-primary",
  danger: "text-sm text-destructive",
  warning: "text-sm text-warning",
  success: "text-sm text-success",
};

export type TextVariant = keyof typeof VARIANTS;

/** 界面文字。`variant` 定字号、字重和颜色；`class` 只用于布局（宽度、对齐、截断）。 */
export function Text(props: {
  variant?: TextVariant;
  children?: JSX.Element;
  class?: string;
  heading?: boolean;
  selectable?: boolean;
  testID?: string;
}) {
  return (
    <BaseText
      role={props.heading ? "header" : undefined}
      testID={props.testID}
      class={`${VARIANTS[props.variant ?? "body"]} ${props.selectable ? "select-text" : ""} ${props.class ?? ""}`}
    >
      {props.children}
    </BaseText>
  );
}
