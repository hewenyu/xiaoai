import { expect, open, test } from "nsh/test";

const openGallery = () => open("./Gallery.tsx", { platform: "web", width: 1280, height: 900 });

test("按钮响应按压，禁用和加载中的按钮不响应", async () => {
  const app = await openGallery();
  await app.press("role:button[primary]");
  await app.press("role:button[danger]");
  await app.press("label:图标按钮");
  await app.waitFor("按了 3 次");
  expect(app.enabled("role:button[disabled]")).toBe(false);
  expect(app.enabled("role:button[loading]")).toBe(false);
  await expect(app.press("role:button[disabled]")).rejects.toMatchObject({ code: "ERR_NSH_TEST_DISABLED" });
  expect(app.texts()).toContain("按了 3 次");
});

test("开关、勾选项和小块把新值交给调用方", async () => {
  const app = await openGallery();
  await app.waitFor("开关=开 勾选项=否 下拉=apple 小块=a");
  await app.press("role:switch[开关]");
  await app.waitFor("开关=关 勾选项=否 下拉=apple 小块=a");
  await app.press("role:checkbox[勾选项]");
  await app.waitFor("开关=关 勾选项=是 下拉=apple 小块=a");
  await app.press("role:button[周二]");
  await app.waitFor("开关=关 勾选项=是 下拉=apple 小块=a,b");
  await app.press("role:button[周一]");
  await app.waitFor("开关=关 勾选项=是 下拉=apple 小块=b");
  expect(app.enabled("role:checkbox[禁用的勾选项]")).toBe(false);
  expect(app.enabled("role:switch[禁用的开关]")).toBe(false);
});

test("下拉选择换值，标签页换页，明细展开收起", async () => {
  const app = await openGallery();
  await app.press("label:下拉选择");
  await app.press("role:option[梨]");
  await app.waitFor("开关=开 勾选项=否 下拉=pear 小块=a");
  await app.waitFor("role:option[梨]", { state: "gone" });

  await app.press("role:tab[第二页]");
  await app.waitFor("当前：two");
  await app.press("role:tab[第一页]");
  await app.waitFor("当前：one");

  expect(app.shows("明细内容")).toBe(false);
  await app.press("role:button[展开明细]");
  await app.waitFor("明细内容");
  await app.press("role:button[展开明细]");
  await app.waitFor("明细内容", { state: "gone" });
});

test("抽屉用按钮打开，用取消、关闭按钮和 Escape 关闭", async () => {
  const app = await openGallery();
  for (const close of [
    () => app.press("role:button[取消]"),
    () => app.press("label:关闭"),
    () => app.keyboard.press("escape"),
  ]) {
    await app.press("role:button[打开抽屉…]");
    await app.waitFor("抽屉内容");
    expect(app.texts()).toContain("提交失败的说明。");
    await close();
    await app.waitFor("抽屉内容", { state: "gone" });
  }
});
