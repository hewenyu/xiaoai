import { Text } from "nsh";
import { Tab, Tabs as BaseTabs } from "nsh/base";
import { focusRing, motion } from "./motion";

export interface TabItem<V extends string> {
  value: V;
  label: string;
}

/** 一排标签页。选中项的底色是同一块指示器，在标签之间滑动。 */
export function Tabs<V extends string>(props: {
  label: string;
  items: TabItem<V>[];
  value: V;
  onChange: (value: V) => void;
}) {
  return (
    <BaseTabs
      accessibilityLabel={props.label}
      class="flex-row gap-1"
      indicatorClass="inset-y-0 rounded-(--radius) bg-primary/15"
    >
      <Each of={props.items} key={(item) => item.value}>
        {(item) => (
          <Tab
            selected={props.value === item().value}
            onPress={() => props.onChange(item().value)}
            class={`group min-h-8 justify-center rounded-(--radius) px-3 hover:bg-muted ${motion.wash} ${focusRing}`}
          >
            <Text class={`text-sm font-medium text-muted-foreground group-selected:text-primary ${motion.wash}`}>
              {item().label}
            </Text>
          </Tab>
        )}
      </Each>
    </BaseTabs>
  );
}
