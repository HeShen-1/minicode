# minicode

minicode 是个人 CLI code agent:单用户、在终端里跑的 REPL,另有一条确定性的管道 / 评测路径。本词汇表固定讨论界面与 TUI 架构时的用语。

## Language

**面(Face)**:
用户看到的一块界面,如状态栏、输入框、工具卡、查看器、权限框。每个面是一个或多个**组件**的呈现。
_Avoid_: 视图、面板、模块(泛指界面时)

**组件(Component)**:
把一份输入渲染成若干终端行的纯函数——不持状态、不读全局、不做 IO,也不知道谁把自己画上屏。
_Avoid_: 控件、widget、渲染器

**宿主(Host)**:
真正把**组件**产出的行写到终端的那一层;一个 TUI 只有一个宿主,终端模式、输出锁与重画策略归它。
_Avoid_: 渲染引擎、屏幕

**适配器(Adapter)**:
迁移期的桥:在调用时把遗留的包级全局快照成**组件**的显式入参;某个面的读者全部迁走后随之删除。
_Avoid_: 桥、wrapper、shim

**会话展示状态(Session display state)**:
REPL 会话里用户可见的事实:模型、档位、token、轮次、上下文占用、思考档位与环境。状态栏与查看器状态页都是它的投影。
_Avoid_: statusState、状态行状态

**档位(Mode)**:
权限档位:default / work / plan / yolo,决定工具调用是否逐条询问。
_Avoid_: 模式、permission level
