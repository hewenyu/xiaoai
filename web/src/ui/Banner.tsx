import { Text, View } from "nsh";
import { IconButton } from "./Button";
import { Icon } from "./Icon";

export type BannerTone = "error" | "warning" | "info";

const TONES: Record<BannerTone, { box: string; text: string; icon: "danger" | "warning" | "muted" }> = {
  error: { box: "border-destructive/40 bg-destructive/10", text: "text-destructive", icon: "danger" },
  warning: { box: "border-warning/40 bg-warning/10", text: "text-warning", icon: "warning" },
  info: { box: "border-border bg-muted", text: "text-muted-foreground", icon: "muted" },
};

/** 需要当场注意的一条消息：出错、配置有问题。有 `onDismiss` 时带关闭按钮。 */
export function Banner(props: { text: string; tone?: BannerTone; onDismiss?: () => void; testID?: string }) {
  const tone = () => TONES[props.tone ?? "error"];
  return (
    <View
      role="alert"
      testID={props.testID}
      class={`flex-row items-center gap-2 rounded-(--radius) border px-3 py-2 ${tone().box}`}
    >
      <Icon name="triangle-alert" tone={tone().icon} size="sm" />
      <Text class={`flex-1 text-sm ${tone().text}`}>{props.text}</Text>
      <If when={props.onDismiss}>
        <IconButton icon="x" label="关闭提示" size="sm" onPress={() => props.onDismiss?.()} />
      </If>
    </View>
  );
}
