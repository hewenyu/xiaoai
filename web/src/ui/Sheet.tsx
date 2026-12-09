import { type JSX, Scroll, Text, View } from "nsh";
import { Sheet as BaseSheet } from "nsh/base";
import { Banner } from "./Banner";
import { IconButton } from "./Button";
import { scrim } from "./surface";

/** 右侧抽屉：标题栏、可滚动的内容和底部的操作按钮。用于字段多的表单。 */
export function Sheet(props: {
  open: boolean;
  onOpenChange: (open: boolean) => void;
  title: string;
  children: JSX.Element;
  /** 操作按钮：先"取消"，最后是主操作。 */
  footer: JSX.Element;
  /** 提交失败的说明，显示在操作按钮上方。 */
  error?: string | null;
  /** 点遮罩是否关闭；有未保存的输入时设为 `false`。 */
  closeOnBackdropPress?: boolean;
}) {
  return (
    <BaseSheet
      open={props.open}
      onOpenChange={({ open }) => props.onOpenChange(open)}
      side="right"
      closeOnBackdropPress={props.closeOnBackdropPress ?? true}
      accessibilityLabel={props.title}
      popupClass="h-full w-full max-w-3xl border-l border-border bg-card shadow-lg"
      backdropClass={scrim}
      footer={
        <View class="gap-3">
          <If when={props.error}>{(message) => <Banner testID="sheet-error" text={message()} />}</If>
          <View class="flex-row justify-end gap-2">{props.footer}</View>
        </View>
      }
      footerClass="border-t border-border px-5 py-3"
    >
      <View class="flex-row items-center justify-between gap-3 border-b border-border px-5 py-3">
        <Text role="header" class="text-base font-semibold text-foreground">
          {props.title}
        </Text>
        <IconButton icon="x" label="关闭" onPress={() => props.onOpenChange(false)} />
      </View>
      <Scroll class="flex-1" contentClass="gap-6 p-5">
        {props.children}
      </Scroll>
    </BaseSheet>
  );
}
