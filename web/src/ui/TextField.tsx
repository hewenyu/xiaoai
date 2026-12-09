import { Text, View, type KeyboardType } from "nsh";
import { Input } from "nsh/base";
import { motion } from "./motion";

const INPUT =
  "min-h-8 rounded-(--radius) border bg-background px-2 py-1 text-sm text-foreground placeholder:text-muted-foreground caret-primary disabled:opacity-40";

/** 带可见标签的单行输入框。标签同时是输入框的 `accessibilityLabel`。 */
export function TextField(props: {
  label: string;
  value: string;
  onChange: (value: string) => void;
  /** 不显示标签（表格行里的输入框，列头已经说明）；读屏仍读它。 */
  labelHidden?: boolean;
  /** 示例值，不代替标签。 */
  placeholder?: string;
  /** 输入框后面的单位，如 `$/1M`。 */
  unit?: string;
  help?: string;
  /** 校验没通过时的说明，显示在输入框下面并取代 `help`。 */
  error?: string | null;
  /** 内容是标识符或数字，用等宽字体。 */
  mono?: boolean;
  masked?: boolean;
  keyboardType?: KeyboardType;
  disabled?: boolean;
  onSubmit?: () => void;
  testID?: string;
  class?: string;
}) {
  const message = () => props.error ?? props.help;
  return (
    <View class={`gap-1 ${props.class ?? ""}`}>
      <If when={!props.labelHidden}>
        <Text class="text-xs font-medium text-muted-foreground">{props.label}</Text>
      </If>
      <View class="flex-row items-center gap-2">
        <Input
          value={props.value}
          onChange={({ value }) => props.onChange(value)}
          onSubmit={() => props.onSubmit?.()}
          placeholder={props.placeholder}
          masked={props.masked}
          keyboardType={props.keyboardType}
          disabled={props.disabled}
          autoCapitalize="none"
          autoCorrect={false}
          autoComplete={props.masked ? "new-password" : "off"}
          accessibilityLabel={props.label}
          accessibilityState={{ invalid: !!props.error }}
          testID={props.testID}
          class={`flex-1 ${INPUT} ${motion.wash}`}
          classList={{
            "font-mono tabular-nums": props.mono,
            "border-destructive": !!props.error,
            "border-input focus:border-ring": !props.error,
          }}
        />
        <If when={props.unit}>
          <Text class="font-mono text-xs text-muted-foreground">{props.unit}</Text>
        </If>
      </View>
      <If when={message()}>
        <Text class={props.error ? "text-xs text-destructive" : "text-xs text-muted-foreground"}>{message()}</Text>
      </If>
    </View>
  );
}
