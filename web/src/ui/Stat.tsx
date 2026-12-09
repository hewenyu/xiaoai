import { Text, View } from "nsh";

/** 状态栏里的一个读数：小标签在上，等宽数字在下。`accent` 用主色强调。 */
export function Stat(props: { label: string; value: string; accent?: boolean; testID?: string }) {
  return (
    <View class="gap-0.5">
      <Text class="text-xs text-muted-foreground">{props.label}</Text>
      <Text
        testID={props.testID}
        class={`font-mono text-lg font-semibold tabular-nums ${props.accent ? "text-primary" : "text-foreground"}`}
      >
        {props.value}
      </Text>
    </View>
  );
}
