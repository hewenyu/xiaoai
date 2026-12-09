import { Image } from "nsh";
import ban from "../icons/ban.svg";
import check from "../icons/check.svg";
import chevronDown from "../icons/chevron-down.svg";
import chevronRight from "../icons/chevron-right.svg";
import logOut from "../icons/log-out.svg";
import pencil from "../icons/pencil.svg";
import plus from "../icons/plus.svg";
import refreshCw from "../icons/refresh-cw.svg";
import timerOff from "../icons/timer-off.svg";
import trash from "../icons/trash-2.svg";
import triangleAlert from "../icons/triangle-alert.svg";
import x from "../icons/x.svg";

const ICONS = {
  ban,
  check,
  "chevron-down": chevronDown,
  "chevron-right": chevronRight,
  "log-out": logOut,
  pencil,
  plus,
  "refresh-cw": refreshCw,
  "timer-off": timerOff,
  trash,
  "triangle-alert": triangleAlert,
  x,
};

export type IconName = keyof typeof ICONS;
export type IconTone = "default" | "muted" | "primary" | "onPrimary" | "danger" | "warning";

const TONES: Record<IconTone, string> = {
  default: "tint-foreground",
  muted: "tint-muted-foreground",
  primary: "tint-primary",
  onPrimary: "tint-primary-foreground",
  danger: "tint-destructive",
  warning: "tint-warning",
};

const SIZES = { sm: "size-3.5", md: "size-4" };

/** Lucide 图标。只作装饰：含义由旁边的文字或所在控件的 `accessibilityLabel` 给出。 */
export function Icon(props: { name: IconName; tone?: IconTone; size?: keyof typeof SIZES; class?: string }) {
  return (
    <Image
      src={ICONS[props.name]}
      accessibilityElementsHidden
      class={`${SIZES[props.size ?? "md"]} ${TONES[props.tone ?? "default"]} ${props.class ?? ""}`}
    />
  );
}
