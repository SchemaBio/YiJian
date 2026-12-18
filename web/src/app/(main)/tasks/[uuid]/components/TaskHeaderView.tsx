'use client';
import { pipelineDisplayName } from '@/lib/builtin-resources';
import { useText } from '@/i18n/useText';
import { translateUI } from '@/i18n/text';



import { taskDisplayCreatedAt, taskDisplayStatus, taskStatusConfig, taskStatusClass } from '@/lib/task-presentation';
import { HoverHint } from '@/components/shared/HoverHint';


import * as React from 'react';
import { Tag } from '@/components/shared/Tag';
import { ArrowLeft, Clock, Clock3, Server, User } from 'lucide-react';
import type { AnalysisTaskDetail } from '../types';

import { ExpiryCell } from '@/components/shared/ResearchPolicy';
import { computeLaunchReasonKey } from '@/lib/task-overall-progress';
import { formatLocalTimestamp } from '@/lib/date-time';

interface TaskHeaderProps {
  TaskCostDetail?: typeof import('@/components/billing').TaskCostDetail;
  task: AnalysisTaskDetail;
  onBack: () => void;
  compact?: boolean;
  completionControl?: React.ReactNode;
}


const executionPhaseLabels: Record<string, string> = {
  waiting_quota: '等待组织名额',
  waiting_capacity: '等待竞价节点',
  dispatching: '申请确认中',
  bootstrapping: '初始化中',
	  diagnostic_hold: '诊断日志保留中',
  running: '计算中',
  archiving: '结果归档中',
	terminating: '释放节点中',
	release_failed: '节点释放失败',
  terminal: '本次执行已结束',
};

const executionReasonLabels: Record<string, string> = {
  ORGANIZATION_INACTIVE: '组织已停用',
  ADMISSION_REJECTED: '余额不足或申请未通过',
  DISPATCH_FAILED: '执行申请未确认，系统正在对账',
  CVM_QUEUE_PAUSED: '计算节点申请已暂停，恢复后将自动重试',
  BOOTSTRAP_FAILED: '节点初始化失败',
  AGENT_EXITED: '节点 Agent 意外退出',
  MAX_RUNTIME: '超过运行时限',
  LEGACY_RECONCILIATION_REQUIRED: '等待管理员核对',
  INSTANCE_STOPPED: '云实例已停止',
	RELEASE_RETRY: '节点释放正在重试',
	RELEASE_FAILED: '节点释放失败，需要管理员处理',
	SEPIIDA_FIRST_REPORT_TIMEOUT: 'Sepiida 未按时收到任务进度',
	INPUT_REFRESH: '输入文件地址暂时无法刷新',
	NODE_FIRST_REPORT_TIMEOUT: '节点首报超时',
	NODE_HEARTBEAT_TIMEOUT: '节点心跳中断超过 5 分钟',
	NODE_INITIALIZATION_TIMEOUT: '节点初始化超过 60 分钟',
	NODE_CALLBACK_AUTH_FAILED: '节点状态关注鉴权失败',
	NODE_CALLBACK_RATE_LIMITED: '节点状态关注被限流',
	NODE_CALLBACK_UPSTREAM_ERROR: '节点状态服务暂时异常',
	NODE_DNS_FAILED: '节点无法解析状态服务域名',
	NODE_TLS_FAILED: '节点与状态服务的 TLS 连接失败',
	BOOTSTRAP_DEPENDENCY_MISSING: '节点镜像缺少启动依赖',
	REFERENCE_DATABASE_FAILED: '参考数据库准备失败',
	INPUT_DOWNLOAD_FAILED: '输入文件下载失败',
	AGENT_START_FAILED: 'Sepiida Agent 启动失败',
};


export function TaskHeaderView({ task, onBack, compact = false, completionControl, TaskCostDetail = () => null }: TaskHeaderProps) {
  const t = useText();
  const statusInfo = taskStatusConfig[taskDisplayStatus(task)];
  const taskVMStatus = task.vmStatus?.toUpperCase();
  const launchReason = computeLaunchReasonKey(task.executionReasonCode, taskVMStatus);
  const formatTime = (value?: string) => (value ? (formatLocalTimestamp(value) ?? value) : '');
  const expiryTextSize = compact ? 'text-xs' : 'text-sm';
  const expiry = task.expiresAt && (
    <span className={`inline-flex items-center gap-1 ${expiryTextSize} text-fg-muted`}>
      {t('research.expiresAt')} <ExpiryCell value={task.expiresAt} format="timestamp" className={expiryTextSize} />
    </span>
  );
  const executionPhaseLabel = task.executionPhase === 'terminal'
    ? taskVMStatus === 'LAUNCH_FAILED'
      ? t("tasks.noComputeNodeCreatedacf8b0")
      : ['TERMINATED', 'RECLAIMED'].includes(taskVMStatus ?? '')
        ? t("tasks.nodeReleased3f8287")
        : executionPhaseLabels[task.executionPhase]
    : executionPhaseLabels[task.executionPhase ?? ''];

  if (compact) return <div className="mb-2 flex min-w-0 flex-wrap items-center gap-2">
    <div className="flex w-full min-w-0 items-center gap-2 sm:w-auto sm:flex-1">
    <HoverHint content={t("tasks.backToTaskListcd3b22")}><button onClick={onBack} aria-label={t("tasks.backToTaskListcd3b22")}  className="shrink-0 rounded p-1.5 text-fg-muted hover:bg-canvas-subtle"><ArrowLeft className="h-4 w-4"/></button></HoverHint>
    <HoverHint content={translateUI(pipelineDisplayName(task.pipelineId ?? '', task.name || task.pipeline, t, task.template), t)}><h1  className="min-w-0 flex-1 truncate text-base font-semibold text-fg-default">{pipelineDisplayName(task.pipelineId ?? '', task.name || task.pipeline, t, task.template)}</h1></HoverHint>
    <Tag variant={statusInfo.variant} className={`yj-task-status-tag ${taskStatusClass(taskDisplayStatus(task))}`}>{translateUI(statusInfo.label, t)}</Tag>
    </div>
    <span className="hidden text-xs text-fg-muted md:inline">{pipelineDisplayName(task.pipelineId ?? '', task.pipeline, t, task.template)} · {task.pipelineVersion}</span>
    <HoverHint content={translateUI(task.id, t)}><span className="shrink-0 text-xs text-fg-muted sm:ml-auto" >{t("tasks.task6fda8e")}{task.id.substring(0,8)}</span></HoverHint>
    <TaskCostDetail taskId={task.id} status={task.status} compact/>
    {expiry}
    {completionControl}
  </div>;

  return (
    <div className="mb-3">
      {/* 返回链接 */}
      <button
        onClick={onBack}
        className="text-sm text-fg-muted hover:text-fg-default mb-2 flex items-center gap-1 transition-colors"
      >
        <ArrowLeft className="w-4 h-4" />
        {t("tasks.backToTaskListcd3b22")}</button>

      {/* 任务标题和状态 */}
      <div className="flex flex-col gap-2 lg:flex-row lg:items-start lg:justify-between">
        <div className="min-w-0">
          <div className="flex items-center gap-3 mb-2">
            <h1 className="text-xl font-semibold text-fg-default">{pipelineDisplayName(task.pipelineId ?? '', task.name || task.pipeline, t, task.template)}</h1>
            <Tag variant={statusInfo.variant} className={`yj-task-status-tag ${taskStatusClass(taskDisplayStatus(task))}`}>{translateUI(statusInfo.label, t)}</Tag>
          </div>

          {/* 任务信息 */}
          <div className="flex flex-wrap items-center gap-x-6 gap-y-2 text-sm text-fg-muted">
            <div className="flex min-w-0 flex-wrap items-center gap-1">
              <span className="font-medium text-fg-default">{t("tasks.sample5be4cb")}</span>
              <span className="select-all break-all font-mono text-xs">{task.sampleId}</span>
              <span className="text-fg-subtle">({task.internalId})</span>
            </div>

            <div className="flex items-center gap-1">
              <span className="font-medium text-fg-default">{t("tasks.analysisPipeline072d06")}</span>
              <span>{pipelineDisplayName(task.pipelineId ?? '', task.pipeline, t, task.template)}</span>
              <span className="text-fg-subtle">{task.pipelineVersion}</span>
            </div>

            <div className="flex items-center gap-1">
              <Clock className="w-3.5 h-3.5" />
              <span className="whitespace-nowrap tabular-nums">{t("tasks.createdAtd28598")}{formatTime(taskDisplayCreatedAt(task))}</span>
            </div>

            <div className="flex items-center gap-1">
              <User className="w-3.5 h-3.5" />
              <span>{task.createdBy}</span>
            </div>

            {task.completedAt && (
              <div className="flex items-center gap-1">
                <span className="font-medium text-fg-default">{t("tasks.completedAt20d088")}</span>
                <span className="whitespace-nowrap tabular-nums">{formatTime(task.completedAt)}</span>
              </div>
            )}
            {expiry}
          </div>

          {task.executionPhase && (
            <div className="mt-3 flex flex-wrap items-center gap-x-4 gap-y-2 rounded-md border border-border-default bg-canvas-inset/40 px-3 py-2 text-xs">
              <span className="inline-flex items-center gap-1.5 font-medium text-fg-default">
                <Server className="h-3.5 w-3.5 text-fg-muted" />
                {t("tasks.executionStage58550e")}{executionPhaseLabel ?? task.executionPhase}
              </span>
              {task.attemptId && <HoverHint content={task.attemptId}><span className="font-mono text-fg-muted" > {t("interface.attempt323ccf")} {task.attemptId.slice(0, 8)}…</span></HoverHint>}
              {task.phaseUpdatedAt && <span className="inline-flex items-center gap-1 whitespace-nowrap tabular-nums text-fg-muted"><Clock3 className="h-3.5 w-3.5" />{formatTime(task.phaseUpdatedAt)}</span>}
              {task.bootstrapLastHeartbeatAt && <span className="whitespace-nowrap tabular-nums text-fg-muted">{t("tasks.lastHeartbeat3b4213")}{formatTime(task.bootstrapLastHeartbeatAt)}</span>}
              {task.dispatchNextRetryAt && <span className="whitespace-nowrap tabular-nums text-fg-muted">{t("tasks.nextRetry23d0ee")}{formatTime(task.dispatchNextRetryAt)}</span>}
              {task.diagnosticHoldUntil && <span className="whitespace-nowrap tabular-nums text-warning-fg">{t("tasks.logsRetainedUntil058b69")}{formatTime(task.diagnosticHoldUntil)}</span>}
              {launchReason ? <span className="text-danger-fg">{t(launchReason)}</span> : task.executionReasonCode && <span className="text-danger-fg">{translateUI(executionReasonLabels[task.executionReasonCode] ?? task.executionReasonCode, t)}</span>}
              {task.diagnosticSummary && <p className="mt-2 max-w-2xl text-xs text-danger-fg">{task.diagnosticSummary}</p>}
            </div>
          )}
        </div>

        {/* 任务ID */}
        <div className="min-w-0 lg:shrink-0 lg:text-right">
          <div className="flex flex-wrap items-center gap-1 text-xs text-fg-muted lg:justify-end">
            <span>{t("history.taskId6fd967")}</span>
            <span className="select-all break-all font-mono">{task.id}</span>
          </div>
          <div className="mt-2 empty:hidden">
            <TaskCostDetail taskId={task.id} status={task.status} />
          </div>
        </div>
      </div>
    </div>
  );
}
