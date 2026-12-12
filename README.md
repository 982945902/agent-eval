![Agent Eval · Replay and compare task evidence](docs/cover.svg)

<p align="center">
  <a href="https://github.com/982945902/agent-telemetry"><img alt="Input · Agent Telemetry" src="https://img.shields.io/badge/input-Agent_Telemetry-285789?style=flat-square"></a>
  <a href="internal/report/report.go"><img alt="Scoring · deterministic" src="https://img.shields.io/badge/scoring-deterministic-12695d?style=flat-square"></a>
  <a href="cmd/agent-eval/main.go"><img alt="CLI and dashboard" src="https://img.shields.io/badge/local-CLI_%2B_dashboard-334155?style=flat-square"></a>
</p>

**如果把结单要求从“有证据”改成“有测试引用”，哪些任务会受影响？** Agent Eval 在同一份快照上运行两条规则，列出判定发生变化的任务、结单序号和对应执行。整个过程在本机完成，无需调用模型。

[复现看板](#复现看板) · [分析自己的任务](#分析自己的任务) · [读懂结果](#读懂结果) · [用于回归检查](#用于回归检查) · [事件采集 ↗](https://github.com/982945902/agent-telemetry)

[![四张演示任务的真实看板。任意证据覆盖四张，测试引用覆盖三张。](docs/dashboard.png)](docs/dashboard.png)

这张截图来自 16 条合成事件。点击 **查看判定变化** 可以找到 `docs` 任务。它有一次提交记录，缺少测试引用。对于一次文档修改，这可能完全合理。是否需要补测，仍由你决定。

## 复现看板

准备好 Go 1.23+、支持 CGO 的 C 编译器、Make 和 Node.js 22+。演示使用独立目录与 `17421`、`17422` 两个本机端口，无需接入真实 Agent 或任务系统。确认两个端口空闲后，从同一父目录克隆两个仓库。

```bash
git clone https://github.com/982945902/agent-telemetry.git
git clone https://github.com/982945902/agent-eval.git
cd agent-eval
make -C ../agent-telemetry build
make build
```

**终端一**　在 `agent-eval` 根目录启动演示接收器。`HOME` 的改动只对本次命令生效。

```bash
HOME="$PWD/bin/demo-home" ../agent-telemetry/bin/agent-telemetry serve --port 17421
```

**终端二**　同样从 `agent-eval` 根目录运行下面的命令。首次执行请使用空的 `bin/demo-home`。看到看板启动后，打开 [固定快照 #16](http://127.0.0.1:17422/?through=16)。

<details>
<summary><strong>展开完整示例</strong> · 写入四张工单，比较两条规则，再启动看板</summary>

```bash
node --input-type=module <<'JS'
import { createTelemetry } from '../agent-telemetry/sdk/typescript/index.mjs'

const endpoint = 'http://127.0.0.1:17421/v1/logs'
const omp = createTelemetry({ component: 'omp', endpoint })
const kata = createTelemetry({ component: 'kata', endpoint })
const tasks = ['parser', 'api', 'cache', 'docs']
for (const id of tasks) {
  const ctx = { sessionId: 'demo', runId: `run-${id}` }
  const tests = id === 'docs' ? 0 : 1
  omp.event('run.started', { model: 'local-demo' }, ctx)
  omp.event('tool.executed', { tool: 'read', ok: true, duration_ms: 12 }, ctx)
  omp.event('run.finished', { status: 'ended', duration_ms: 230 }, ctx)
  kata.event('kata.issue.closed', {
    issue_uid: id, reason: 'done', evidence_count: 1 + tests,
    test_count: tests, commit_count: 1,
  }, ctx)
}
await Promise.all([omp.close(), kata.close()])
if (omp.dropped + kata.dropped) throw Error('Check the demo collector')
JS

(
  export PATH="$PWD/bin:$PWD/../agent-telemetry/bin:$PATH"
  export HOME="$PWD/bin/demo-home"
  agent-eval sync
  agent-eval compare --through 16
  agent-eval serve --port 17422
)
```

`compare` 应报告 4 张符合条件的工单、1 张失去覆盖、0 张新增覆盖。`changes` 里唯一的 `issue_uid` 是 `docs`。再次运行会追加新事件，`--through 16` 仍读取第一次的结果。结束时在两个终端分别按 `Ctrl+C`。

</details>

## 分析自己的任务

Eval 通过 `PATH` 中的 `agent-telemetry replay` 增量读取事件。两个项目分别保管自己的 SQLite 数据库。若你已经在运行 [Agent Telemetry](https://github.com/982945902/agent-telemetry#接入日常工作流)，可以直接使用日常数据。

```bash
export PATH="$PWD/bin:$HOME/.local/bin:$PATH"
agent-eval sync
agent-eval serve
```

打开 [本机评测看板](http://127.0.0.1:17322/)。服务每 15 秒尝试同步。输入截止序号可以固定快照，点击 **读取最新** 可回到当前数据。上游暂时不可用时，看板保留上次成功的结果并标记同步异常。

| 你想了解什么 | 看板入口 | 判断依据 |
| --- | --- | --- |
| 哪些任务缺了测试引用？ | [证据对比](http://127.0.0.1:17322/#evidence) | 在同一快照上逐项比较两种规则 |
| 用户是否认可这次交付？ | [实战反馈](http://127.0.0.1:17322/#feedback) | 明确评价与推断信号分开呈现 |
| 哪次执行关闭了任务？ | [任务证据](http://127.0.0.1:17322/?view=linked#tasks) | 执行 ID 或唯一匹配的结单回执 |
| 哪个工具反复出错？ | [OMP 执行](http://127.0.0.1:17322/#runs) | 展开执行编号查看失败工具与用量 |
| 新埋点能关联到执行吗？ | [原生接入](http://127.0.0.1:17322/#sources) | 分开核对 Jev、Foldport、Intercom 的原生与旁路事件 |

## 读懂结果

**证据覆盖率的分母是任务。** 每张 Kata 工单只看最后一次关闭或重开。只有关闭原因是 `done` 的工单进入分母。`evidence-v1` 检查是否有任意证据，`test-reference-v1` 检查是否有测试引用。两者都不能证明测试已经通过。

**执行结果和用户验收独立计算。** 同一会话可能包含多次 OMP 执行。Eval 通过明确的标识关联，找不到唯一匹配时保留“未匹配”或“回执冲突”。任务重开后，之前的评价不再用于新的结单。

**反馈有明确的作用范围。** 启用 Telemetry 的 OMP 扩展后，主会话中的直接交互可产生以下记录。

| 输入示例 | 归属 |
| --- | --- |
| `验收通过` | 当前执行，或执行刚结束时的首次输入 |
| `team#task1 验收不通过` | 本次执行中有匹配回执的指定工单 |
| `重新写一下`、`这样不错` | 仅作为返工或认可的推断信号，供复核 |

反馈记录包含分类、规则和事件序号，不保留输入原话。可以查看[回执匹配实现](internal/report/feedback.go)和[执行归属规则](internal/assessment/runs.go)。

## 用于回归检查

先运行 `sync`，再把返回的 `through` 传给后续命令。这样即使有新事件到达，三条命令也会评估相同的任务集合。下面的例子需要 `jq`。

```bash
(
  N=$(agent-eval sync | jq -er '.through | select(. > 0)') || exit 2
  agent-eval report  --through "$N" | jq '.summary'
  agent-eval compare --through "$N" | jq '.changes'
  agent-eval check   --through "$N" --max-lost 0
)
```

| `check` 退出码 | 含义 |
| --- | --- |
| `0` | 失去覆盖的任务数在阈值内 |
| `1` | 失去覆盖的任务数超过 `--max-lost`，新增覆盖不会抵消它 |
| `2` | 无可评估任务、快照不存在、协议不受支持，或命令执行出错 |

四任务示例在阈值 `0` 时返回 `1`，阈值 `1` 时返回 `0`。要在不同机器上复核，请保留同一份输入事件、截止序号和 Eval 代码版本。

<details>
<summary><strong>本机部署、JSON 接口与开发检查</strong></summary>

- 运行 `make install` 安装 macOS 用户级 launchd 服务。安装脚本需要 Node.js，且 `agent-telemetry` 必须已在 `PATH` 中。
- `bash scripts/install-macos.sh disable` 停用服务，保留 `~/.local/share/agent-eval/eval.sqlite`。`--db` 指向 Eval 自己的数据库，不能传入采集库。
- 服务仅监听 `127.0.0.1`。读取 `GET /health` 查看同步状态，使用 `GET /v1/report` 或 `GET /v1/compare` 获取 JSON。两个查询都支持 `?through=N`。
- 运行 `make check` 执行 Go 竞态测试、`go vet` 和安装脚本语法检查。评分实现在 [internal/report](internal/report)。

</details>
