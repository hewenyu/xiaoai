import { type JSX, View } from "nsh";

/** 卡片里与上方内容用一条细线隔开的一段。 */
export function CardSection(props: { children: JSX.Element }) {
  return <View class="border-t border-border">{props.children}</View>;
}

/**
 * 一块内容区域：卡片底色和一圈细边。`header` 是顶部的标题行。
 * `inset` 用于卡片或抽屉里面再分出的一小块（表单里的一行子表单、一段只读的读数）。
 */
export function Card(props: {
  children: JSX.Element;
  header?: JSX.Element;
  inset?: boolean;
  testID?: string;
  class?: string;
}) {
  return (
    <View
      testID={props.testID}
      class={`border border-border ${props.inset ? "rounded-(--radius) bg-background" : "rounded-(--radius-lg) bg-card"} ${props.class ?? ""}`}
    >
      <If when={props.header}>
        <View class="flex-row flex-wrap items-center gap-3 border-b border-border px-4 py-3">{props.header}</View>
      </If>
      {props.children}
    </View>
  );
}
