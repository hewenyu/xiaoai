import { type JSX, Text, View } from "nsh";
import { Collapsible } from "nsh/base";
import { Icon } from "./Icon";
import { focusRing, motion } from "./motion";

/** 可展开的明细区：一行标题，点它展开或收起下面的内容。 */
export function Disclosure(props: {
  label: string;
  open: boolean;
  onOpenChange: (open: boolean) => void;
  children: JSX.Element;
  testID?: string;
}) {
  return (
    <Collapsible open={props.open} reveal content={props.children}>
      <View
        role="button"
        accessibilityState={{ expanded: props.open }}
        onPress={() => props.onOpenChange(!props.open)}
        testID={props.testID}
        class={`min-h-8 flex-row items-center gap-2 px-4 hover:bg-muted active:bg-accent ${motion.wash} ${focusRing}`}
      >
        <Icon
          name="chevron-right"
          tone="muted"
          size="sm"
          class={`${motion.control} ${props.open ? "rotate-90" : "rotate-0"}`}
        />
        <Text class="text-xs font-medium text-muted-foreground">{props.label}</Text>
      </View>
    </Collapsible>
  );
}
