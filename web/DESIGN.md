# 管理台的设计标准

`or-arbiter` 管理台的视觉语言、Token 和动效清单。通用规则在 `.agents/skills/nsh-design-guides/`，这里只写本应用的取值。工程结构和 API 契约在 [docs/admin-console.md](../docs/admin-console.md)。

## 目标平台和任务

只有桌面浏览器（`nsh package --target web`，桌面 idiom）。使用者是一位管理员，主要任务依次是：看当前每个路由组最便宜的可用端点和它的折数；处理异常节点（解除冷却、拉黑）；调整红线和时间窗。

密度是紧凑档：按钮 32pt（表格行内 24pt），表格行不低于 32pt，表头 28pt。

## 主题 Token

全部颜色在 `theme.json` 里，界面代码只用 Token 类名。应用固定为深色（`nsh.json` 的 `appearance`），`theme.json` 只定义 `dark`。

| Token | 值 | 用途 |
|---|---|---|
| `background` | `#0B0C0E` | 页面底色、输入框底色 |
| `card` | `#121418` | 卡片、顶栏、抽屉 |
| `muted`、`popover` | `#191C22` | 表头、悬停、下拉列表 |
| `secondary` | `#1F232B` | 普通按钮、中性徽标 |
| `accent` | `#232832` | 按下、列表高亮项 |
| `border` / `input` | `#262A33` / `#343A46` | 分隔线 / 输入框和开关的边 |
| `foreground` / `muted-foreground` | `#E6E8EB` / `#8B93A1` | 正文 / 次要文字 |
| `primary`、`primary-hover`、`primary-active` | `#D95F2B`、`#E8703A`、`#C2521F` | 锈橙：第 1 顺位、升舱跳数、主操作、当前页签、焦点环（`ring`） |
| `success` / `warning` / `destructive` | `#3FB950` / `#D29922` / `#E5484D` | 可用 / 冷却 / 故障与危险操作 |
| `scrim` | `#000000` | 抽屉背后的遮罩（60% 不透明度） |
| `radius-sm`、`radius`、`radius-lg` | 2、4、6pt | 徽标和勾选框 / 控件和弹出层 / 卡片 |
| `font-mono` | Menlo、Consolas、DejaVu Sans Mono | 标识符、价格、倒计时 |

锈橙是有限的强调预算：一张路由组卡片里只有第 1 顺位那一行用它，请求流水里只有升舱过的跳数（`Hop 1` 及以上）用它。除升舱徽标外，带色徽标只表示健康、冷却、故障三种状态，其余徽标是中性色。状态不只靠颜色，徽标里都有文字。

## 文字

`src/ui/Text.tsx` 的 `variant` 是全部字号和颜色的来源。界面文字 12、14、16pt 三档，状态栏的读数 18pt；数字和标识符用等宽字体加 `tabular-nums`，表格里的数值列右对齐。

## 控件

`src/ui/` 的每个控件包一个 `nsh/base` 元素，只接受 `variant`、`size`、状态和内容，不接受颜色。新的外观先加成这里的变体。`Gallery.tsx` 展示每个控件的每种状态：`cd web && nsh run Gallery.tsx --target web`。

可交互的控件都有 `hover:`、`active:`、`focus-visible:`（2pt 的 `ring`）和 `disabled:`（40% 不透明度）四种状态。图标是 `src/icons/` 里的 Lucide SVG，经 `Icon` 组件着色；图标只作装饰，含义由文字或 `accessibilityLabel` 给出。

## 动效

动效 Token 在 `src/ui/motion.ts`。打开"减少动态效果"时过渡不播放（`motion-reduce:`、`createMotion` 的默认行为）。

| Token | 取值 | 用途 |
|---|---|---|
| `wash` | 颜色过渡 120 ms，ease-out | 悬停、选中 |
| `press` | 120 ms，按下缩到 0.97 | 按钮、可按下的小块 |
| `control` | 180 ms，ease-out | 开关、勾选框、展开箭头 |
| `popup` | 240 ms，从透明、上移 4pt、0.97 倍进场 | 下拉列表 |
| `pageEnter` | 240 ms，淡入并上移 4pt | 页面切换 |

### 动效清单

| 界面 | 变化 | 动效 |
|---|---|---|
| 全部 | 按钮悬停、按下 | `wash` 底色；`press` 缩放 |
| 全部 | 页签切换 | 选中底色是 `Tabs` 的一块指示器，由 nsh 原生滑到新页签；页面内容 `pageEnter` |
| 全部 | 下拉列表打开、关闭 | `popup` 进场；退场只淡出 |
| 锁屏 | 登录中 | 按钮变暗并禁用，无动画 |
| 看板 | 倒计时、价格、流水更新 | 不加动效：每秒变化的数字和 5 秒一次的数据刷新 |
| 看板 | 未入池节点展开、收起 | `Collapsible` 的 `reveal` 高度弹簧；箭头 `control` 旋转 90° |
| 看板 | 表格行悬停 | `wash` |
| 路由组 | 启停开关 | 滑块 `control` 平移，轨道变主色；整行变暗无过渡 |
| 路由组 | 编辑抽屉打开、关闭 | `Sheet` 从右侧滑入，遮罩淡入（nsh 原生） |
| 路由组 | 勾选精度、选星期、选快捷档位 | `control` / `press` |
| 路由组 | 红线价格、UTC 子窗口预览随输入更新 | 不加动效：跟随每次按键 |
| 设置 | 开关 | 同上 |
| 设置 | 保存成功 | "已保存"直接出现，无动画 |
