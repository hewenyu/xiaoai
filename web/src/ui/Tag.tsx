import { Text, View } from "nsh";
import { IconButton } from "./Button";

/** 列表里可以移除的一项（黑名单里的供应商）。 */
export function Tag(props: { label: string; removeLabel: string; onRemove: () => void }) {
  return (
    <View class="flex-row items-center gap-1 rounded-(--radius) border border-border bg-secondary ps-2">
      <Text class="font-mono text-xs text-secondary-foreground">{props.label}</Text>
      <IconButton icon="x" label={props.removeLabel} size="sm" onPress={props.onRemove} />
    </View>
  );
}
