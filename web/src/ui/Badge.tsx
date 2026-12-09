import { Text, View } from "nsh";

export type BadgeTone = "neutral" | "primary" | "success" | "warning" | "danger";

const TONES: Record<BadgeTone, { box: string; text: string }> = {
  neutral: { box: "border-border bg-secondary", text: "text-muted-foreground" },
  primary: { box: "border-primary/40 bg-primary/15", text: "text-primary" },
  success: { box: "border-success/40 bg-success/10", text: "text-success" },
  warning: { box: "border-warning/40 bg-warning/10", text: "text-warning" },
  danger: { box: "border-destructive/40 bg-destructive/10", text: "text-destructive" },
};

/** 一个短状态或分类。多数用 `neutral`；`primary` 只给升舱跳数（`Hop 1` 及以上），其余带色的只给健康、冷却、故障状态。 */
export function Badge(props: { label: string; tone?: BadgeTone; testID?: string }) {
  const tone = () => TONES[props.tone ?? "neutral"];
  return (
    <View testID={props.testID} class={`self-start rounded-(--radius-sm) border px-1.5 py-0.5 ${tone().box}`}>
      <Text class={`font-mono text-xs ${tone().text}`}>{props.label}</Text>
    </View>
  );
}
