import { Text } from "nsh";
import { Button as BaseButton } from "nsh/base";
import { Icon, type IconName, type IconTone } from "./Icon";
import { focusRing, motion } from "./motion";

export type ButtonVariant = "primary" | "secondary" | "outline" | "ghost" | "danger";
export type ControlSize = "sm" | "md";

const VARIANTS: Record<ButtonVariant, { box: string; text: string; icon: IconTone }> = {
  primary: {
    box: "border-primary bg-primary hover:bg-primary-hover active:bg-primary-active",
    text: "text-primary-foreground",
    icon: "onPrimary",
  },
  secondary: {
    box: "border-border bg-secondary hover:bg-accent active:bg-input",
    text: "text-secondary-foreground",
    icon: "default",
  },
  outline: {
    box: "border-input bg-transparent hover:bg-muted active:bg-accent",
    text: "text-foreground",
    icon: "default",
  },
  ghost: {
    box: "border-transparent bg-transparent hover:bg-muted active:bg-accent",
    text: "text-muted-foreground",
    icon: "muted",
  },
  danger: {
    box: "border-destructive/40 bg-destructive/10 hover:bg-destructive/20 active:bg-destructive/40",
    text: "text-destructive",
    icon: "danger",
  },
};

const SIZES: Record<ControlSize, { box: string; square: string; text: string }> = {
  sm: { box: "min-h-6 gap-1 px-2", square: "size-6", text: "text-xs" },
  md: { box: "min-h-8 gap-2 px-3", square: "size-8", text: "text-sm" },
};

const FRAME = `flex-row items-center justify-center rounded-(--radius) border ${motion.press} ${focusRing} disabled:opacity-40`;

/** 带文字的按钮。`primary` 只给一个决策区里的默认提交。 */
export function Button(props: {
  label: string;
  onPress: () => void;
  variant?: ButtonVariant;
  size?: ControlSize;
  icon?: IconName;
  disabled?: boolean;
  /** 操作进行中：不能再按，外观略暗。 */
  loading?: boolean;
  /** 同屏有多个同名按钮时，读屏和测试用它区分。 */
  accessibilityLabel?: string;
  testID?: string;
  class?: string;
}) {
  const variant = () => VARIANTS[props.variant ?? "secondary"];
  const size = () => SIZES[props.size ?? "md"];
  return (
    <BaseButton
      disabled={props.disabled || props.loading}
      onPress={props.onPress}
      accessibilityLabel={props.accessibilityLabel}
      testID={props.testID}
      class={`${FRAME} ${variant().box} ${size().box} ${props.class ?? ""}`}
      classList={{ "opacity-70": props.loading }}
    >
      <If when={props.icon}>{(icon) => <Icon name={icon()} tone={variant().icon} size="sm" />}</If>
      <Text class={`font-medium ${variant().text} ${size().text}`}>{props.label}</Text>
    </BaseButton>
  );
}

/** 只有图标的方形按钮；`label` 是读屏和测试看到的名字。 */
export function IconButton(props: {
  icon: IconName;
  label: string;
  onPress: () => void;
  variant?: ButtonVariant;
  size?: ControlSize;
  disabled?: boolean;
  testID?: string;
}) {
  const variant = () => VARIANTS[props.variant ?? "ghost"];
  return (
    <BaseButton
      disabled={props.disabled}
      onPress={props.onPress}
      accessibilityLabel={props.label}
      testID={props.testID}
      class={`${FRAME} ${variant().box} ${SIZES[props.size ?? "md"].square}`}
    >
      <Icon name={props.icon} tone={variant().icon} size="sm" />
    </BaseButton>
  );
}
