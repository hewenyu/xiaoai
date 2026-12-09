import { Text, View } from "nsh";
import { Select as BaseSelect } from "nsh/base";
import { Icon } from "./Icon";
import { focusRing, motion } from "./motion";
import { popupSurface, scrim } from "./surface";

export interface SelectOption<V extends string = string> {
  value: V;
  title: string;
}

/** 从列表里选一个值。`label` 可见时显示在上方；不可见时仍是读屏听到的名字。 */
export function Select<V extends string>(props: {
  label: string;
  options: SelectOption<V>[];
  value: V;
  onChange: (value: V) => void;
  /** 不显示标签（工具栏里的筛选器）。 */
  labelHidden?: boolean;
  testID?: string;
  class?: string;
}) {
  const title = () => props.options.find((option) => option.value === props.value)?.title ?? props.value;
  return (
    <View class={`gap-1 ${props.class ?? ""}`}>
      <If when={!props.labelHidden}>
        <Text class="text-xs font-medium text-muted-foreground">{props.label}</Text>
      </If>
      <BaseSelect
        items={props.options}
        value={props.value}
        onChange={({ value }) => {
          const chosen = props.options.find((option) => option.value === value);
          if (chosen) props.onChange(chosen.value);
        }}
        accessibilityLabel={props.label}
        offset={4}
        cover={false}
        popupClass={`${popupSurface} ${motion.popup}`}
        popupStartingClass={motion.popupEnter}
        popupEndingClass={motion.popupExit}
        backdropClass={scrim}
        itemClass="rounded-(--radius-sm) px-2 py-1.5 text-sm text-popover-foreground focus:bg-accent selected:text-primary disabled:opacity-40"
        trigger={
          <View
            testID={props.testID}
            class={`min-h-8 flex-row items-center justify-between gap-2 rounded-(--radius) border border-input bg-background px-2 hover:bg-muted aria-expanded:border-ring ${motion.wash} ${focusRing}`}
          >
            <Text class="text-sm text-foreground">{title()}</Text>
            <Icon name="chevron-down" tone="muted" size="sm" />
          </View>
        }
      />
    </View>
  );
}
