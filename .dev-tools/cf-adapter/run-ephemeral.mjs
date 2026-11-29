// run-ephemeral 是 eucli-run.json 的极薄隔离调度脚本：
// 所有构建与测试动作都在 eucli-cf 临时分支的工作树与运行区内执行，
// 对主源码树与 C 盘零写入。仅使用 Node 内置模块，不依赖 node_modules。
import { spawnSync } from 'node:child_process'
import path from 'node:path'
import process from 'node:process'
import { fileURLToPath } from 'node:url'

const repoRoot = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '..', '..')
const ephemeralPackagePrefix = '000-ephemeral/pkg-'

function fail(message) {
  process.stderr.write(`[cf-ephemeral] ${message}\n`)
  process.exit(1)
}

// cmdQuote 为 cmd.exe 命令串中的单个参数加引号：空串与含空格或
// cmd 元字符的参数一律用双引号包裹，内部双引号成对转义。
function cmdQuote(value) {
  const text = String(value)
  if (text !== '' && !/[\s"&|<>^()%!]/.test(text)) {
    return text
  }
  return `"${text.replace(/"/g, '""')}"`
}

// cfInvocation 返回调用 eucli-cf 的启动方式：Windows 下经由
// cmd.exe /d /s /c 执行 eucli-cf.cmd，避开 .cmd shim 的 ENOENT。
function cfInvocation(args) {
  if (process.platform !== 'win32') {
    return { command: 'eucli-cf', args }
  }
  const line = ['eucli-cf.cmd', ...args.map(cmdQuote)].join(' ')
  return { command: 'cmd.exe', args: ['/d', '/s', '/c', line] }
}

// runCf 以指定工作目录执行 eucli-cf，stdio 由调用方按用途决定。
function runCf(args, cwd, stdio) {
  const invocation = cfInvocation(args)
  return spawnSync(invocation.command, invocation.args, { cwd, encoding: 'utf8', stdio })
}

// cfJson 调用 eucli-cf 并解析 stdout JSON；退出码非 0 时用 reason 或输出报错。
function cfJson(args, cwd) {
  const result = runCf(args, cwd, ['ignore', 'pipe', 'pipe'])
  const stdout = String(result.stdout ?? '').trim()
  let parsed = null
  try {
    parsed = JSON.parse(stdout)
  } catch {
    parsed = null
  }
  if (result.status !== 0) {
    const stderr = String(result.stderr ?? '').trim()
    const reason = parsed?.reason ?? stderr ?? ''
    throw new Error(`eucli-cf ${args.join(' ')} 失败: ${reason || stdout || `退出码 ${result.status}`}`)
  }
  if (parsed === null) {
    throw new Error(`eucli-cf ${args.join(' ')} 输出不是合法 JSON: ${stdout || '<空>'}`)
  }
  return parsed
}

// waitJob 等待作业结束：running 时继续等待，最多 6 轮；最终未成功则报错。
function waitJob(jobId, cwd) {
  let job = null
  for (let round = 0; round < 6; round += 1) {
    job = cfJson(['wait', jobId, '--timeout', '300'], cwd)
    if (job.state !== 'running') {
      break
    }
  }
  if (job?.state !== 'succeeded') {
    throw new Error(`作业 ${jobId} 未成功结束（state=${job?.state ?? 'unknown'}）`)
  }
  return job
}

// waitEphemeralBranch 等待临时分支备好工作树与依赖，返回其工作树路径。
function waitEphemeralBranch(branch, jobId, cwd) {
  const finished = waitJob(jobId, cwd)
  const worktree = finished.result?.worktree
  if (!worktree) {
    throw new Error(`临时分支 ${branch} 未返回工作树`)
  }
  if (finished.result?.depsStatus === 'failed') {
    throw new Error(`临时分支 ${branch} 依赖准备失败`)
  }
  return worktree
}

// retireBranch 退役临时分支并等待作业结束，成功后向 stderr 留下可读记录。
function retireBranch(branch, cwd) {
  const job = cfJson(['branch', 'retire', branch], cwd)
  waitJob(job.id, cwd)
  process.stderr.write(`[cf-ephemeral] retired ${branch}\n`)
}

// parsePackageOutput 解析打包子命令的单行 JSON，并确认 zipPath 事实完整。
function parsePackageOutput(stdout) {
  const text = String(stdout ?? '').trim()
  let parsed = null
  try {
    parsed = JSON.parse(text)
  } catch {
    throw new Error(`打包输出不是合法 JSON: ${text || '<空>'}`)
  }
  if (typeof parsed.zipPath !== 'string' || parsed.zipPath.trim() === '') {
    throw new Error(`打包输出缺少 zipPath: ${text}`)
  }
  return parsed
}

// runPackage 打包：开临时分支 → 分支内制作本体 ZIP → 成功时保留分支并输出事实 JSON；
// 失败时立即退役刚开出的临时分支，不把半成品分支留给下一个人。
function runPackage() {
  const branch = `000-ephemeral/pkg-${Date.now().toString(36)}-${process.pid}`
  let branchCreated = false
  try {
    const job = cfJson(['branch', 'new', branch], repoRoot)
    branchCreated = true
    const worktree = waitEphemeralBranch(branch, job.id, repoRoot)
    const result = runCf(
      ['exec', '--branch', branch, '--', 'go', '-C', '.dev-tools', 'run', './cf-adapter', 'package'],
      worktree,
      ['ignore', 'pipe', 'inherit'],
    )
    if (result.status !== 0) {
      throw new Error(`临时分支 ${branch} 打包失败（退出码 ${result.status}）`)
    }
    const parsed = parsePackageOutput(result.stdout)
    process.stdout.write(`${JSON.stringify({ ...parsed, branch })}\n`)
  } catch (error) {
    if (branchCreated) {
      try {
        retireBranch(branch, repoRoot)
      } catch (retireError) {
        process.stderr.write(`[cf-ephemeral] 退役 ${branch} 失败: ${retireError.message}\n`)
      }
    }
    throw error
  }
}

// runPackageCleanup 退役残留临时打包分支：优先使用显式分支，缺省时扫描全部残留。
function runPackageCleanup() {
  const targetBranch = String(process.argv[3] || '').trim()
  const retired = []
  if (targetBranch !== '') {
    if (!targetBranch.startsWith(ephemeralPackagePrefix)) {
      throw new Error(`拒绝退役非临时打包分支: ${targetBranch}`)
    }
    retireBranch(targetBranch, repoRoot)
    retired.push(targetBranch)
  } else {
    const status = cfJson(['status'], repoRoot)
    for (const item of status.branches ?? []) {
      const name = String(item?.name ?? '')
      if (!name.startsWith(ephemeralPackagePrefix)) {
        continue
      }
      retireBranch(name, repoRoot)
      retired.push(name)
    }
  }
  process.stdout.write(`${JSON.stringify({ status: 'ok', retired })}\n`)
}

// runTest 在临时分支内执行正式回归测试，无论结果如何都退役该分支。
function runTest() {
  const branch = `000-ephemeral/test-${Date.now().toString(36)}-${process.pid}`
  const job = cfJson(['branch', 'new', branch], repoRoot)
  const worktree = waitEphemeralBranch(branch, job.id, repoRoot)
  let exitCode = 1
  try {
    const result = runCf(
      ['exec', '--branch', branch, '--', 'go', 'test', './pkg/...', './src/...', './cmd/...'],
      worktree,
      ['ignore', 'inherit', 'inherit'],
    )
    exitCode = result.status ?? 1
  } finally {
    retireBranch(branch, repoRoot)
  }
  process.exit(exitCode)
}

// main 按子命令分发；未知子命令直接报错退出。
const commands = {
  package: runPackage,
  'package-cleanup': runPackageCleanup,
  test: runTest,
}

const command = commands[String(process.argv[2] || '')]
if (command === undefined) {
  fail(`未知子命令: ${process.argv[2] ?? '<空>'}（支持 package / package-cleanup / test）`)
}

try {
  command()
} catch (error) {
  fail(error.message)
}
