import { Text } from "nsh";
import { Checkbox as BaseCheckbox } from "nsh/base";
import { Icon } from "./Icon";
import { focusRing, motion } from "./motion";

/** 一个独立的勾选项。`mono` 用于标识符形式的标签。 */
export function Checkbox(props: {
  label: string;
  checked: boolean;
  onChange: (checked: boolean) => void;
  mono?: boolean;
  disabled?: boolean;
  /** 同屏有同名勾选项时，读屏和测试用它区分。 */
  accessibilityLabel?: string;
  testID?: string;
}) {
  return (
    <BaseCheckbox
      checked={props.checked}
      onChange={({ checked }) => props.onChange(checked)}
      disabled={props.disabled}
      accessibilityLabel={props.accessibilityLabel}
      testID={props.testID}
      class={`flex-row items-center gap-2 rounded-(--radius-sm) ${focusRing}`}
      indicatorClass={`size-4 items-center justify-center rounded-(--radius-sm) border border-input bg-background checked:border-primary checked:bg-primary disabled:opacity-40 ${motion.control}`}
      indicator={
        <If when={props.checked}>
          <Icon name="check" tone="onPrimary" size="sm" />
        </If>
      }
    >
      <Text class={props.mono ? "font-mono text-sm text-foreground" : "text-sm text-foreground"}>{props.label}</Text>
    </BaseCheckbox>
  );
}
