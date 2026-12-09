import { AlertDialog } from "nsh/base";

/** 危险操作前的确认框：`confirmLabel` 是红色的确认按钮，另一个是“取消”。确认时得到 `true`。 */
export async function confirmDestructive(options: {
  title: string;
  description: string;
  confirmLabel: string;
}): Promise<boolean> {
  const { action } = await AlertDialog.show({
    title: options.title,
    description: options.description,
    actions: [
      { id: "cancel", label: "取消", role: "cancel" },
      { id: "confirm", label: options.confirmLabel, role: "destructive" },
    ],
  });
  return action === "confirm";
}
