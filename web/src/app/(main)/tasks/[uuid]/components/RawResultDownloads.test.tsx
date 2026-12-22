import * as React from 'react';
import { fireEvent, render, screen, waitFor } from '@testing-library/react';
import { afterEach, beforeEach, expect, it, vi } from 'vitest';
import { RawResultDownloads } from './RawResultDownloads';
import { api } from '@/lib/api';

const localeState = vi.hoisted(() => ({ value: 'zh-CN' as 'zh-CN' | 'zh-Hant' | 'en' | 'es-419' }));
vi.mock('@/components/providers/LocaleProvider', () => ({ useAppLocale: () => localeState.value }));
vi.mock('@/lib/api', () => ({ api: { get: vi.fn(), post: vi.fn(), download: vi.fn() } }));
vi.mock('@/lib/runtime-config', () => ({ getRuntimeBackendFlavor: () => 'squid' }));
vi.mock('@schema/ui-kit', () => ({ Button: ({ children, onClick, disabled }: { children: React.ReactNode; onClick?: () => void; disabled?: boolean }) => <button onClick={onClick} disabled={disabled}>{children}</button> }));
vi.mock('@/components/shared', () => ({ AppModal: ({ open, children, footer }: { open: boolean; children: React.ReactNode; footer: React.ReactNode }) => open ? <div role="dialog">{children}{footer}</div> : null }));

const quote = (kind: string) => ({ id: 'paid-grant', kind, filename: `sample.${kind}`, size_bytes: 100, credits: 1, charged_at: new Date().toISOString(), expires_at: new Date(Date.now() + 3 * 3600_000).toISOString() });
const issued = (filename: string, expired = false) => ({ id: 'paid-grant', filename, url: `https://bucket.cos.ap-guangzhou.myqcloud.com/${filename}?signed=true`, credits_charged: 1, expires_at: new Date(Date.now() + (expired ? -60_000 : 1800_000)).toISOString(), grant_expires_at: new Date(Date.now() + 3 * 3600_000).toISOString(), refresh_after: new Date(Date.now() - 60_000).toISOString(), remaining_issues: 11, traffic_limit_bps: 83886080, ip_bound: false });

beforeEach(() => {
  localeState.value = 'zh-CN';
  vi.clearAllMocks();
  vi.spyOn(HTMLAnchorElement.prototype, 'click').mockImplementation(() => {});
});
afterEach(() => { vi.restoreAllMocks(); });

for (const kind of ['bam', 'zip']) {
  it(`recovers a paid ${kind} grant as a direct COS link without proxying file data`, async () => {
    vi.mocked(api.get).mockImplementation(async path => path.endsWith('/active') ? [quote(kind)] : { attempt_id: 'attempt', zip_status: 'ready', zip: { id: 'zip', filename: 'sample.zip', credits: 1, size_bytes: 100 }, bams: [], missing: [] });
    vi.mocked(api.post).mockResolvedValue(issued(`sample.${kind}`));
    render(<RawResultDownloads taskId="task" />);
    fireEvent.click(await screen.findByRole('button', { name: '取回已付费链接' }));
    fireEvent.click(screen.getByRole('button', { name: '取回下载链接' }));
    const link = await screen.findByRole('link', { name: '开始下载 / 续传' });
    expect(link).toHaveAttribute('href', `https://bucket.cos.ap-guangzhou.myqcloud.com/sample.${kind}?signed=true`);
    expect(api.download).not.toHaveBeenCalled();
    expect(api.post).toHaveBeenCalledWith('/v1/tasks/task/downloads/issue', { quote_id: 'paid-grant' });
    expect(screen.queryByText(/绑定申请 IP/)).not.toBeInTheDocument();
    expect(screen.getByText(/申请截止/)).toBeInTheDocument();
  });
}

it('keeps an expired link available for free refresh of the same paid grant', async () => {
  vi.mocked(api.get).mockImplementation(async path => path.endsWith('/active') ? [quote('bam')] : { attempt_id: 'attempt', zip_status: 'ready', bams: [], missing: [] });
  vi.mocked(api.post).mockResolvedValueOnce(issued('sample.bam', true)).mockResolvedValueOnce(issued('sample.bam'));
  render(<RawResultDownloads taskId="task" />);
  fireEvent.click(await screen.findByRole('button', { name: '取回已付费链接' }));
  fireEvent.click(screen.getByRole('button', { name: '取回下载链接' }));
  await screen.findByText('链接已到期，请免费刷新');
  expect(screen.queryByRole('link', { name: '开始下载 / 续传' })).not.toBeInTheDocument();
  fireEvent.click(screen.getByRole('button', { name: '免费刷新链接' }));
  await screen.findByRole('link', { name: '开始下载 / 续传' });
  await waitFor(() => expect(api.post).toHaveBeenCalledTimes(2));
  expect(api.post).toHaveBeenLastCalledWith('/v1/tasks/task/downloads/issue', { quote_id: 'paid-grant' });
});

it('shows VCF workflow outputs and hides BAM and WES content even while loading',async()=>{
 let finish!:(catalog:unknown)=>void;
 vi.mocked(api.get).mockImplementation(async path=>path.endsWith('/active')?[]:new Promise(resolve=>{finish=resolve;}));
 render(<RawResultDownloads taskId="task" template="vcf2anno"/>);
 expect(screen.queryByText('去重复 BAM')).not.toBeInTheDocument();
 expect(screen.getByText('VCF 注释结果 ZIP')).toBeInTheDocument();
 expect(screen.getByText('规范化 VCF 及 TBI 索引')).toBeInTheDocument();
 expect(screen.getByText('VEP 注释 VCF 及 TBI 索引')).toBeInTheDocument();
 expect(screen.getByText('VCF 预处理统计')).toBeInTheDocument();
 expect(screen.getByText('性别推算结果及说明')).toBeInTheDocument();
 expect(screen.getByText('流程摘要')).toBeInTheDocument();
 finish({attempt_id:'attempt',zip_status:'ready',bams:[],missing:[],bam_status:'available'});
 await screen.findByRole('button',{name:'下载原始 ZIP · 1 积分'});
 expect(screen.queryByText('去重复 BAM')).not.toBeInTheDocument();
 expect(screen.queryByText(/线粒体 VCF/)).not.toBeInTheDocument();
});

it('opens the latest ZIP link immediately and reopens it without another quote or charge', async () => {
 const catalog = {attempt_id:'attempt',zip_status:'ready',zip:{id:'zip',filename:'sample.zip',credits:1,size_bytes:100},bams:[],missing:[]};
 vi.mocked(api.get).mockImplementation(async path => path.endsWith('/active') ? [] : catalog);
 vi.mocked(api.post).mockImplementation(async path => path.endsWith('/prepare') ? catalog : path.endsWith('/quote') ? {...quote('zip'),charged_at:undefined} : issued('sample.zip'));
 render(<RawResultDownloads taskId="task"/>);
 fireEvent.click(await screen.findByRole('button',{name:'下载原始 ZIP · 1 积分'}));
 const pay=await screen.findByRole('button',{name:/支付.*ZIP/});
 fireEvent.click(pay);fireEvent.click(pay);
 await screen.findByRole('link',{name:'开始下载 / 续传'});
 expect(screen.getByRole('status')).toHaveTextContent('sample.zip');
 expect(api.post).toHaveBeenCalledTimes(3);
 expect(HTMLAnchorElement.prototype.click).toHaveBeenCalledTimes(1);
 fireEvent.click(screen.getByRole('button',{name:'下载原始 ZIP · 1 积分'}));
 expect(api.post).toHaveBeenCalledTimes(3);
});

it('prepares a missing ZIP after confirmation and issues the link once it is ready', async () => {
 const catalog = {attempt_id:'attempt',bams:[],missing:[]};
 let preparing = false;
 vi.mocked(api.get).mockImplementation(async path => path.endsWith('/active') ? [] : {...catalog,zip_status:preparing?'ready':'missing'});
 vi.mocked(api.post).mockImplementation(async path => {
   if (path.endsWith('/prepare')) { preparing = true; return {...catalog,zip_status:'building'}; }
   if (path.endsWith('/quote')) return {...quote('zip'),charged_at:undefined};
   return issued('sample.zip');
 });
 render(<RawResultDownloads taskId="task"/>);
 fireEvent.click(await screen.findByRole('button',{name:'下载原始 ZIP · 1 积分'}));
 expect(api.post).not.toHaveBeenCalled();
 fireEvent.click(screen.getByRole('button',{name:/支付.*ZIP/}));
 await waitFor(() => expect(api.post).toHaveBeenCalledTimes(1));
 expect(api.post).toHaveBeenCalledWith('/v1/tasks/task/downloads/prepare',{});
 await screen.findByRole('link',{name:'开始下载 / 续传'},{timeout:6500});
 expect(api.post).toHaveBeenNthCalledWith(2,'/v1/tasks/task/downloads/quote',{kind:'zip'});
 expect(api.post).toHaveBeenNthCalledWith(3,'/v1/tasks/task/downloads/issue',{quote_id:'paid-grant'});
 expect(HTMLAnchorElement.prototype.click).toHaveBeenCalledTimes(1);
},10000);

it('does not quote or charge for a ZIP that fails to build', async () => {
 const catalog = {attempt_id:'attempt',zip_status:'missing',bams:[],missing:[]};
 vi.mocked(api.get).mockImplementation(async path => path.endsWith('/active') ? [] : catalog);
 vi.mocked(api.post).mockResolvedValue({...catalog,zip_status:'failed',zip_error:'ZIP build failed'});
 render(<RawResultDownloads taskId="task"/>);
 fireEvent.click(await screen.findByRole('button',{name:'下载原始 ZIP · 1 积分'}));
 fireEvent.click(screen.getByRole('button',{name:/支付.*ZIP/}));
 await waitFor(() => expect(screen.getByRole('dialog')).toHaveTextContent('ZIP build failed'));
 expect(api.post).toHaveBeenCalledTimes(1);
 expect(HTMLAnchorElement.prototype.click).not.toHaveBeenCalled();
});

it('updates missing-output notices and zip errors immediately when locale changes', async () => {
 localeState.value = 'en';
 const catalog = {
   attempt_id: 'attempt',
   zip_status: 'failed',
   zip_error: '原始结果打包失败，请重试；未扣除积分',
   bams: [],
   missing: [
     'upd 未产生或未声明',
     'mt_vcf 未归档（旧版工作流未声明线粒体 VCF 时无法恢复原始文件）',
     'BAM 1 未归档或名称不唯一',
   ],
 };
 vi.mocked(api.get).mockImplementation(async path => path.endsWith('/active') ? [] : catalog);
 const view = render(<RawResultDownloads taskId="task" />);
 await screen.findByText('View omitted outputs (3 items)');
 expect(screen.getByText('UPD was not produced or declared')).toBeInTheDocument();
 expect(screen.getByText('Mitochondrial VCF was not archived (the original file cannot be recovered when a legacy workflow did not declare a mitochondrial VCF)')).toBeInTheDocument();
 expect(screen.getByText('BAM 1 is not archived or its name is ambiguous')).toBeInTheDocument();
 expect(screen.getByRole('alert')).toHaveTextContent('Failed to package raw results. Please retry; no credits were charged.');

 localeState.value = 'zh-Hant';
 view.rerender(<RawResultDownloads taskId="task" />);
 expect(await screen.findByText('查看未包含的輸出（3 項）')).toBeInTheDocument();
 expect(screen.getByText('UPD 未產生或未宣告')).toBeInTheDocument();
 expect(screen.getByText('粒線體 VCF 未封存（舊版工作流程未宣告粒線體 VCF 時無法復原原始檔案）')).toBeInTheDocument();
 expect(screen.getByText('BAM 1 未封存或名稱不唯一')).toBeInTheDocument();
 expect(screen.getByRole('alert')).toHaveTextContent('原始結果打包失敗，請重試；未扣除積分');
});
