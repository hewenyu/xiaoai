import { Text, View } from "nsh";

/** 没有内容时的说明：发生了什么，以及下一步做什么。 */
export function Empty(props: { title: string; hint?: string }) {
  return (
    <View class="items-center gap-1 px-4 py-8">
      <Text class="text-sm text-foreground">{props.title}</Text>
      <If when={props.hint}>
        <Text class="text-xs text-muted-foreground">{props.hint}</Text>
      </If>
    </View>
  );
}
