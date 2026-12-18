import { act, fireEvent, render, screen, waitFor, within } from '@testing-library/react';
import { beforeEach, describe, expect, it, vi } from 'vitest';
import { tasksApi } from '@/lib/tasks';
import { formatLocalTimestamp } from '@/lib/date-time';
import type { TaskProgressResponse } from '@/types/task';
import { TaskRuntimeTab } from './TaskRuntimeTab';
import { TaskHeaderView } from './TaskHeaderView';

vi.mock('@/lib/tasks', () => ({
  tasksApi: {
    getProgress: vi.fn(),
    getLogs: vi.fn(),
    retryResultImport: vi.fn(),
  },
}));

const getProgress = vi.mocked(tasksApi.getProgress);
const getLogs = vi.mocked(tasksApi.getLogs);
const retryResultImport = vi.mocked(tasksApi.retryResultImport);

function progressResponse(overrides: Partial<TaskProgressResponse> = {}): TaskProgressResponse {
  return {
    id: 'task-1',
    uuid: 'task-1',
    name: 'SingleWES',
    template: 'SingleWES',
    status: 'running',
    progress: 42,
    created_at: '2026-09-29T00:00:00Z',
    ...overrides,
  };
}

describe('TaskRuntimeTab', () => {
  beforeEach(() => {
    vi.clearAllMocks();
    getLogs.mockResolvedValue('');
  });

  it('shows full identifiers and exposes separate keyboard-scrollable steps and logs', async () => {
    const task = {
      id: '00c148c6-505f-4651-b6b6-60b9b819fc85',
      sampleId: 'cbeb5bb5-1111-4222-8333-123456789abc',
      name: 'SingleWES', internalId: 'HG002', pipeline: 'SingleWES', pipelineVersion: 'v1',
      status: 'running' as const, createdAt: '2026-09-29T00:00:00Z', createdBy: '1',
    };
    getProgress.mockResolvedValue(progressResponse({
      tasks: [{ id: '1', workflow_id: task.id, name: 'Align', job_name: 'call-Align', status: 'running' }],
    }));
    getLogs.mockResolvedValue('Workflow started');
    render(<>
      <TaskHeaderView task={task} onBack={vi.fn()} />
      <TaskRuntimeTab taskId={task.id} initialStatus={task.status} />
    </>);
    expect(screen.getByText(task.id)).toBeVisible();
    expect(screen.getByText(task.sampleId)).toBeVisible();
    const steps = await screen.findByLabelText('工作流步骤');
    const logs = screen.getByLabelText('执行日志');
    expect(steps).toHaveTextContent('call-Align');
    expect(logs).toHaveTextContent('Workflow started');
    expect(steps.tabIndex).toBe(0);
    expect(logs.tabIndex).toBe(0);
  });

  it('shows analysis, node and Agent liveness as independent states and refreshes them', async () => {
    getProgress
      .mockResolvedValueOnce(progressResponse({
        analysis_progress: {
          percent: 42,
          profile_version: 'germline-v2-progress-1',
          active_stages: ['alignment'],
          stages: [{ code: 'alignment', label: '预处理与比对', weight: 30, percent: 50, status: 'running' }],
        },
        node_liveness: { state: 'delayed', last_seen_at: '2026-09-29T00:00:00Z' },
        agent_liveness: {
          state: 'online',
          last_collected_at: '2026-09-29T00:00:01Z',
          last_progress_push_at: '2026-09-29T00:00:02Z',
          collection_status: 'ok',
        },
      }))
      .mockResolvedValueOnce(progressResponse({
        analysis_progress: {
          percent: 43,
          profile_version: 'germline-v2-progress-1',
          active_stages: ['alignment'],
          stages: [{ code: 'alignment', label: '预处理与比对', weight: 30, percent: 55, status: 'running' }],
        },
        node_liveness: { state: 'delayed', last_seen_at: '2026-09-29T00:00:00Z' },
        agent_liveness: {
          state: 'offline',
          last_collected_at: '2026-09-29T00:00:01Z',
          last_progress_push_at: '2026-09-29T00:00:02Z',
          collection_status: 'error',
          error_code: 'collection_failed',
        },
      }));

    render(<TaskRuntimeTab taskId="task-1" initialStatus="running" />);

    const analysisHeading = await screen.findByRole('heading', { name: '分析进度' });
    expect(analysisHeading).toBeInTheDocument();
    expect(screen.getByText('正在进行：预处理与比对')).toBeInTheDocument();

    const nodePanel = screen.getByRole('heading', { name: '计算节点' }).closest('.yj-panel');
    const agentPanel = screen.getByRole('heading', { name: 'Sepiida Agent' }).closest('.yj-panel');
    expect(nodePanel).not.toBeNull();
    expect(agentPanel).not.toBeNull();
    expect(within(nodePanel as HTMLElement).getByText('延迟')).toBeInTheDocument();
    expect(within(agentPanel as HTMLElement).getByText('在线')).toBeInTheDocument();
    expect(within(agentPanel as HTMLElement).getByText(/最近采集：/)).toBeInTheDocument();
    expect(within(agentPanel as HTMLElement).getByText(/最近进度上报：/)).toBeInTheDocument();

    fireEvent.click(screen.getByRole('button', { name: '刷新' }));
    await waitFor(() => {
      expect(within(agentPanel as HTMLElement).getByText('离线')).toBeInTheDocument();
      expect(within(agentPanel as HTMLElement).getByText(/最近一次采集异常/)).toBeInTheDocument();
    });
    expect(getProgress).toHaveBeenCalledTimes(2);
  });

  it('renders legacy progress responses without liveness fields', async () => {
    getProgress.mockResolvedValue(progressResponse({
      status: 'failed',
      progress: 0,
      execution_phase: 'terminal',
    }));

    render(<TaskRuntimeTab taskId="task-1" initialStatus="failed" />);

    expect(await screen.findByText(/工作流：SingleWES/)).toBeInTheDocument();
    expect(screen.queryByRole('heading', { name: '计算节点' })).not.toBeInTheDocument();
    expect(screen.queryByRole('heading', { name: 'Sepiida Agent' })).not.toBeInTheDocument();
    expect(screen.getByRole('progressbar', { name: '任务总进度' })).toHaveAttribute('aria-valuenow', '0');
  });

  it('shows initialization before the workflow starts and updates on reported milestones', async () => {
    getProgress.mockResolvedValueOnce(progressResponse({
      status: 'queued', progress: 0, execution_phase: 'bootstrapping', bootstrap_phase: 'references', result_import_status: 'pending',
    })).mockResolvedValueOnce(progressResponse({
      status: 'queued', progress: 0, execution_phase: 'bootstrapping', bootstrap_phase: 'downloading', result_import_status: 'pending',
    }));
    render(<TaskRuntimeTab taskId="task-1" initialStatus="queued" />);
    const bar = await screen.findByRole('progressbar', { name: '任务总进度' });
    expect(bar).toHaveAttribute('aria-valuenow', '14');
    expect(screen.getByText('正在准备参考数据')).toBeVisible();
    expect(screen.queryByRole('heading', { name: '分析进度' })).toBeNull();
    fireEvent.click(screen.getByRole('button', { name: '刷新' }));
    await waitFor(() => expect(bar).toHaveAttribute('aria-valuenow', '16'));
    expect(screen.getByText('正在下载分析输入文件')).toBeVisible();
  });

  it('recovers a failed structured import from the archived attempt', async () => {
    getProgress
      .mockResolvedValueOnce(progressResponse({ status: 'completed', result_import_status: 'failed', result_import_attempts: 1 }))
      .mockResolvedValueOnce(progressResponse({ status: 'completed', result_import_status: 'success', result_import_attempts: 2 }));
    retryResultImport.mockResolvedValue(progressResponse({ status: 'completed', result_import_status: 'success', result_import_attempts: 2 }));
    const onResultImportChange = vi.fn().mockResolvedValue(undefined);

    render(<TaskRuntimeTab taskId="task-1" initialStatus="completed" onResultImportChange={onResultImportChange} />);

    fireEvent.click(await screen.findByRole('button', { name: '重新导入结果' }));
    await waitFor(() => expect(retryResultImport).toHaveBeenCalledWith('task-1'));
    await waitFor(() => expect(onResultImportChange).toHaveBeenCalledTimes(1));
  });

  it('offers recovery when an old completed task is still marked importing', async () => {
    getProgress.mockResolvedValue(progressResponse({ status: 'completed', result_import_status: 'running', result_import_attempts: 1 }));

    render(<TaskRuntimeTab taskId="task-1" initialStatus="completed" />);

    expect(await screen.findByRole('button', { name: '恢复导入' })).toBeInTheDocument();
  });

  it('uses the amber banner style and keeps the unavailable-logs banner mounted across refreshes until logs succeed', async () => {
    vi.useFakeTimers({ shouldAdvanceTime: false });
    try {
      let resolveSecondProgress!: (value: TaskProgressResponse) => void;
      let rejectSecondLogs!: (reason?: unknown) => void;
      const queuedProgress = progressResponse({
        status: 'queued',
        progress: 0,
        execution_phase: 'bootstrapping',
      });

      getProgress
        .mockResolvedValueOnce(queuedProgress)
        .mockImplementationOnce(() => new Promise<TaskProgressResponse>((resolve) => { resolveSecondProgress = resolve; }))
        .mockResolvedValueOnce(queuedProgress);
      getLogs
        .mockRejectedValueOnce(new Error('no log file available'))
        .mockImplementationOnce(() => new Promise<string>((_resolve, reject) => { rejectSecondLogs = reject; }))
        .mockResolvedValueOnce('bootstrap started');

      render(<TaskRuntimeTab taskId="task-1" initialStatus="queued" />);

      await act(async () => {
        await Promise.resolve();
      });

      const banner = screen.getByText('任务日志暂时不可用');
      expect(banner).toHaveClass('bg-amber-50', 'text-amber-800', 'border-amber-200', 'dark:bg-amber-950', 'dark:text-amber-200');
      expect(banner).not.toHaveClass('bg-warning-subtle');

      await act(async () => {
        vi.advanceTimersByTime(5000);
        await Promise.resolve();
      });

      // Still mounted and the exact same element while the background poll is in flight.
      expect(getLogs).toHaveBeenCalledTimes(2);
      expect(screen.getByText('任务日志暂时不可用')).toBe(banner);

      // Overlapping timer tick while the previous poll is still in flight is skipped.
      await act(async () => {
        vi.advanceTimersByTime(5000);
        await Promise.resolve();
      });
      expect(getLogs).toHaveBeenCalledTimes(2);

      await act(async () => {
        resolveSecondProgress(queuedProgress);
        rejectSecondLogs(new Error('no log file available'));
        await Promise.resolve();
      });

      expect(screen.getByText('任务日志暂时不可用')).toBe(banner);

      await act(async () => {
        vi.advanceTimersByTime(5000);
        await Promise.resolve();
      });

      expect(screen.queryByText('任务日志暂时不可用')).not.toBeInTheDocument();
      expect(screen.getByLabelText('执行日志')).toHaveTextContent('bootstrap started');
    } finally {
      vi.useRealTimers();
    }
  });

  it('formats header and workflow timestamps in local YYYY-MM-DD HH:mm:ss with uniform header font size', async () => {
    const createdAt = '2026-12-18T14:43:16+08:00';
    const completedAt = '2026-12-18T15:07:08+08:00';
    const expiresAt = '2027-01-17T06:43:16Z';
    const stepStart = '2026-12-13T11:52:49Z';
    const task = {
      id: '00c148c6-505f-4651-b6b6-60b9b819fc85',
      sampleId: 'cbeb5bb5-1111-4222-8333-123456789abc',
      name: 'SingleWES', internalId: 'HG002', pipeline: 'SingleWES', pipelineVersion: 'v1',
      status: 'completed' as const, createdAt, completedAt, expiresAt, createdBy: '1',
    };
    getProgress.mockResolvedValue(progressResponse({
      status: 'completed',
      tasks: [{ id: '1', workflow_id: task.id, name: 'Align', job_name: 'call-Align', status: 'success', start_time: stepStart }],
    }));

    render(<>
      <TaskHeaderView task={task} onBack={vi.fn()} />
      <TaskRuntimeTab taskId={task.id} initialStatus={task.status} />
    </>);

    expect(screen.getByText(new RegExp(formatLocalTimestamp(createdAt)!))).toBeInTheDocument();
    expect(screen.getByText(formatLocalTimestamp(completedAt)!)).toBeInTheDocument();
    const expiryValue = screen.getByText(formatLocalTimestamp(expiresAt)!);
    expect(expiryValue).toHaveClass('text-sm');
    expect(expiryValue).not.toHaveClass('text-xs');
    expect(await screen.findByText(formatLocalTimestamp(stepStart)!)).toBeInTheDocument();
  });

  it('shows the full attempt UUID, amber waiting-instance banner, and updated instance wording', async () => {
    const attemptId = '9f1c2e3a-4b5d-6789-abcd-ef0123456789';
    const task = {
      id: '00c148c6-505f-4651-b6b6-60b9b819fc85',
      sampleId: 'cbeb5bb5-1111-4222-8333-123456789abc',
      name: 'SingleWES', internalId: 'HG002', pipeline: 'SingleWES', pipelineVersion: 'v1',
      status: 'queued' as const, executionPhase: 'waiting_capacity', attemptId,
      createdAt: '2026-12-18T14:43:16+08:00', createdBy: '1',
    };
    getProgress.mockResolvedValue(progressResponse({
      status: 'queued',
      progress: 0,
      vm_status: 'WAITING_CAPACITY',
      execution_phase: 'waiting_capacity',
      attempt_id: attemptId,
    }));

    render(<>
      <TaskHeaderView task={task} onBack={vi.fn()} />
      <TaskRuntimeTab taskId={task.id} initialStatus={task.status} />
    </>);

    await screen.findByText('系统会自动重试，不会重复扣除本次任务积分。');
    expect(screen.getAllByText(new RegExp(attemptId)).length).toBeGreaterThanOrEqual(2);
    expect(screen.queryByText(/9f1c2e3a…/)).not.toBeInTheDocument();

    const banner = screen.getByText('系统会自动重试，不会重复扣除本次任务积分。').closest('div.rounded-md');
    expect(banner).toHaveClass('bg-amber-50', 'text-amber-800', 'border-amber-200');
    expect(banner).not.toHaveClass('bg-warning-subtle');

    expect(screen.getByText('实例')).toBeInTheDocument();
    expect(screen.queryByText(/竞价/)).not.toBeInTheDocument();
    expect(screen.getAllByText('等待实例资源').length).toBeGreaterThanOrEqual(1);
    expect(screen.getAllByText(/等待实例/).length).toBeGreaterThanOrEqual(1);
  });

  it('auto-scrolls execution logs to bottom unless the user scrolls up, and resumes at bottom', async () => {
    getProgress.mockResolvedValue(progressResponse({ status: 'running' }));
    getLogs
      .mockResolvedValueOnce('line-1')
      .mockResolvedValueOnce('line-1\nline-2')
      .mockResolvedValueOnce('line-1\nline-2\nline-3')
      .mockResolvedValueOnce('line-1\nline-2\nline-3\nline-4');

    render(<TaskRuntimeTab taskId="task-1" initialStatus="running" />);
    const pre = await screen.findByLabelText('执行日志');

    let scrollHeight = 400;
    Object.defineProperty(pre, 'clientHeight', { configurable: true, value: 100 });
    Object.defineProperty(pre, 'scrollHeight', { configurable: true, get: () => scrollHeight });

    // Trigger refresh #1 while pinned at bottom -> jumps to new scrollHeight.
    scrollHeight = 500;
    fireEvent.click(screen.getByRole('button', { name: '刷新' }));
    await waitFor(() => expect(pre).toHaveTextContent('line-2'));
    expect(pre.scrollTop).toBe(500);

    // User scrolls up away from bottom -> next refresh must preserve scrollTop.
    pre.scrollTop = 120;
    fireEvent.scroll(pre);
    scrollHeight = 700;
    fireEvent.click(screen.getByRole('button', { name: '刷新' }));
    await waitFor(() => expect(pre).toHaveTextContent('line-3'));
    expect(pre.scrollTop).toBe(120);

    // User scrolls back to bottom -> next refresh resumes auto-scrolling.
    pre.scrollTop = 598; // 700 - 598 - 100 = 2 <= 8
    fireEvent.scroll(pre);
    scrollHeight = 900;
    fireEvent.click(screen.getByRole('button', { name: '刷新' }));
    await waitFor(() => expect(pre).toHaveTextContent('line-4'));
    expect(pre.scrollTop).toBe(900);
  });
});
