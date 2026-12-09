import { Text } from "nsh";
import { Switch as BaseSwitch } from "nsh/base";
import { focusRing, motion } from "./motion";

/** 立即生效的开关。没有可见 `label` 时用 `accessibilityLabel` 说明它控制什么。 */
export function Switch(props: {
  checked: boolean;
  onChange: (checked: boolean) => void;
  label?: string;
  accessibilityLabel?: string;
  disabled?: boolean;
  testID?: string;
}) {
  return (
    <BaseSwitch
      checked={props.checked}
      onChange={({ checked }) => props.onChange(checked)}
      disabled={props.disabled}
      accessibilityLabel={props.accessibilityLabel}
      testID={props.testID}
      class={`flex-row items-center gap-2 self-start rounded-(--radius) ${focusRing}`}
      trackClass={`h-5 w-9 rounded-full bg-input p-0.5 checked:bg-primary disabled:opacity-40 ${motion.control}`}
      thumbClass={`size-4 rounded-full bg-foreground checked:translate-x-4 checked:bg-primary-foreground ${motion.control}`}
    >
      <If when={props.label}>
        <Text class="text-sm text-foreground">{props.label}</Text>
      </If>
    </BaseSwitch>
  );
}
