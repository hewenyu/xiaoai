import type { MotionOptions } from "nsh";

/** 动效 Token：时长、缓动和按压缩放。控件只从这里取，不各自写数值。 */
const REDUCED = "motion-reduce:transition-none";

export const motion = {
  /** 悬停、选中等颜色变化：120 ms。 */
  wash: `transition-colors duration-[120ms] ease-out ${REDUCED}`,
  /** 按钮按下：颜色 120 ms，整体缩到 0.97。 */
  press: `transition duration-[120ms] ease-out active:scale-[0.97] ${REDUCED} motion-reduce:active:scale-100`,
  /** 开关、勾选等控件状态：180 ms。 */
  control: `transition duration-[180ms] ease-out ${REDUCED}`,
  /** 弹出层进场 240 ms；`popupEnter`、`popupExit` 是它的起止状态。 */
  popup: `transition duration-[240ms] ease-out ${REDUCED}`,
  popupEnter: "opacity-0 -translate-y-1 scale-[0.97]",
  popupExit: "opacity-0",
} as const;

export const focusRing = "focus-visible:ring-2 focus-visible:ring-ring";

/** 页面切换进场：淡入并上移 4pt，240 ms。给 `createMotion`。 */
export const pageEnter: MotionOptions = {
  enter: { keyframes: { opacity: [0, 1], translateY: [4, 0] } },
  duration: 240,
  easing: "easeOut",
};
