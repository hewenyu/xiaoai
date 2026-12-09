import { Text } from "nsh";
import { Toggle, ToggleGroup } from "nsh/base";
import { focusRing, motion } from "./motion";

export interface ChipOption<V extends string = string> {
  value: V;
  label: string;
}

/**
 * 一排可按下的小块：`selected` 里的值处于按下状态。多选（星期）和单选（快捷档位）都用它，
 * 由 `onToggle` 的处理决定。
 */
export function ToggleChips<V extends string>(props: {
  options: ChipOption<V>[];
  selected: V[];
  onToggle: (value: V) => void;
  mono?: boolean;
}) {
  return (
    <ToggleGroup class="flex-row flex-wrap gap-1">
      <Each of={props.options} key={(option) => option.value}>
        {(option) => (
          <Toggle
            pressed={props.selected.includes(option().value)}
            onChange={() => props.onToggle(option().value)}
            class={`group min-h-6 justify-center rounded-(--radius) border border-input px-2 hover:bg-muted active:bg-accent aria-pressed:border-primary aria-pressed:bg-primary/15 ${motion.press} ${focusRing}`}
          >
            <Text
              class={`text-xs text-muted-foreground group-aria-pressed:text-primary ${props.mono ? "font-mono tabular-nums" : ""}`}
            >
              {option().label}
            </Text>
          </Toggle>
        )}
      </Each>
    </ToggleGroup>
  );
}
