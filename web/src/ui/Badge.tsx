import { Text, View } from "nsh";

export type BadgeTone = "neutral" | "primary" | "success" | "warning" | "danger";

const TONES: Record<BadgeTone, { box: string; text: string }> = {
  neutral: { box: "border-border bg-secondary", text: "text-muted-foreground" },
  primary: { box: "border-primary/40 bg-primary/15", text: "text-primary" },
  success: { box: "border-success/40 bg-success/10", text: "text-success" },
  warning: { box: "border-warning/40 bg-warning/10", text: "text-warning" },
  danger: { box: "border-destructive/40 bg-destructive/10", text: "text-destructive" },
};

/** 一个短状态或分类。多数用 `neutral`；`primary` 只标升舱跳数（`Hop 1` 及以上）；`success` 标可用和成功，`warning` 标冷却和非 `5xx` 的失败，`danger` 标 `5xx`。 */
export function Badge(props: { label: string; tone?: BadgeTone; testID?: string }) {
  const tone = () => TONES[props.tone ?? "neutral"];
  return (
    <View testID={props.testID} class={`self-start rounded-(--radius-sm) border px-1.5 py-0.5 ${tone().box}`}>
      <Text class={`font-mono text-xs ${tone().text}`}>{props.label}</Text>
    </View>
  );
}
