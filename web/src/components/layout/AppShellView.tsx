'use client';


import { useText } from '@/i18n/useText';
import { chineseText, localizeDisplay, type TextTranslator } from '@/i18n/text';


import * as React from 'react';
import { usePublicResult } from '@/components/shared/PublicResultContext';
import { usePathname } from 'next/navigation';
import Link from 'next/link';
import Image from 'next/image';
import { Info, Menu, Settings, Shield, X } from 'lucide-react';
import { Breadcrumb, type BreadcrumbItem } from '@schema/ui-kit';

import { useSidebarState } from '@/hooks/useSidebarState';
import { useMediaQuery } from '@/hooks/useMediaQuery';

import { ResearchUseBadge } from '@/components/shared/ResearchPolicy';

import { mainNavItems, sidebarNavConfig } from '@/config/navigation';



interface AppShellProps {
  path?: string;
  extraTools?: React.ReactNode;
  SidebarNav: typeof import('./SidebarNav').SidebarNav;
  MobileNav: typeof import('./MobileNav').MobileNav;
  BillingDisplay: typeof import('@/components/BillingDisplay').BillingDisplay;
  SupportDialog: typeof import('@/components/support/SupportDialog').SupportDialog;
  AnnouncementButton: typeof import('@/components/announcements/Announcements').AnnouncementButton;
  AnnouncementBanners: typeof import('@/components/announcements/Announcements').AnnouncementBanners;

  children: React.ReactNode;
}

/**
 * 路径段到中文标签的映射
 */
const pathLabelMap: Record<string, string> = {
  // 主模块
  dashboard: '概览',
  samples: '样本管理',
  lab: '实验中心',
  data: '数据管理',
  pipeline: '流程中心',
  analysis: '分析中心',
  reports: '报告中心',
  history: '历史检出',
  tasks: '任务中心',
  admin: '平台管理',
  settings: '系统设置',
  about: '关于',
  privacy: '隐私协议',
  billing: '费用中心',
  recharge: '充值',
  // 样本管理子页面
  new: '新建',
  import: '批量导入',
  pedigree: '家系管理',
  // 实验中心子页面
  sequencers: '测序仪',
  // 数据管理子页面
  samplesheet: '上机表',
  matching: '数据匹配',
  // 流程中心子页面
  bed: 'BED 文件',
  'gene-list': '基因列表',
  database: '数据库管理',
  baseline: '基线管理',
  templates: '报告服务',
  config: '流程配置',
  // 分析中心子页面
  running: '进行中',
  pending: '待解读',
  completed: '已完成',
  // 报告中心子页面
  review: '待审核',
  released: '已发放',
  // 系统设置子页面
  permissions: '权限管理',
  ai: 'AI 设置',
  storage: '管理员设置',
};

/**
 * 一级路径对应的默认子页面标签
 */
const defaultSubPageMap: Record<string, string> = {
  '/samples': '样本列表',
  '/lab': '上机表',
  '/data': '数据列表',
  '/pipeline': '流程列表',
  '/analysis': '任务列表',
  '/tasks': '任务列表',
  '/reports': '报告列表',
  '/billing': '费用概览',
  '/settings': '个人设置',
};

/**
 * Generate breadcrumbs from pathname
 */
function getBreadcrumbs(pathname: string, t: TextTranslator = chineseText): BreadcrumbItem[] {
  const segments = pathname.split('/').filter(Boolean);
  if (segments.length === 0) return [];

  const items: BreadcrumbItem[] = [];
  let currentPath = '';

  for (const segment of segments) {
    currentPath += `/${segment}`;
    // Find label from navigation config or path label map
    const navItem = mainNavItems.find(item => item.href === `/${segment}`);
    const detailLabel = currentPath.startsWith('/tasks/') && segment !== 'new'
      ? t("common.taskInterpretation3d0bb1")
      : currentPath.startsWith('/samples/') && !pathLabelMap[segment]
        ? t("tasks.sampleDetailsb6d180")
        : undefined;
    const label = detailLabel || navItem?.label || pathLabelMap[segment] || segment;
    items.push({ label: t(label), href: currentPath });
  }

  // 如果是一级路径，添加默认子页面标签
  const defaultSubPage = defaultSubPageMap[pathname];
  if (defaultSubPage) {
    items.push({ label: t(defaultSubPage) });
  }

  // Last item should not have href (current page)
  if (items.length > 0) {
    delete items[items.length - 1].href;
  }

  return items;
}

/**
 * AppShell provides the main application layout structure.
 * Includes Sidebar with navigation and Main Content area.
 * Handles responsive behavior for different viewport sizes.
 */
export function AppShellView({ children, path, extraTools, SidebarNav, MobileNav, BillingDisplay, SupportDialog, AnnouncementButton, AnnouncementBanners }: AppShellProps) {
  const t = useText();
  const actualPath = usePathname();
  const pathname = path ?? actualPath;
  const publicResult = usePublicResult();
  const fixedTaskWorkspace = /^\/tasks\/[^/]+$/.test(pathname) || pathname === '/history';
  const { collapsed, setCollapsed } = useSidebarState();
  const isMobile = useMediaQuery('(max-width: 767px)');
  const narrowHeader = useMediaQuery('(max-width: 479px)');
  const isTablet = useMediaQuery('(min-width: 768px) and (max-width: 1279px)');
  const [mobileMenuOpen, setMobileMenuOpen] = React.useState(false);

  // Auto-collapse sidebar on tablet (only on initial detection)
  const hasAutoCollapsed = React.useRef(false);
  React.useEffect(() => {
    if (isTablet && !collapsed && !hasAutoCollapsed.current) {
      setCollapsed(true);
      hasAutoCollapsed.current = true;
    }
    // Reset when leaving tablet mode
    if (!isTablet) {
      hasAutoCollapsed.current = false;
    }
  }, [isTablet, collapsed, setCollapsed]);

  // Determine current section from pathname
  const currentSection = React.useMemo(() => {
    const segments = pathname.split('/').filter(Boolean);
    return segments[0] || 'samples';
  }, [pathname]);

  // Generate breadcrumbs from pathname
  const breadcrumbs = React.useMemo(() => getBreadcrumbs(pathname, t).map(item => publicResult ? {label:item.label} : item), [pathname, t, publicResult]);

  if (isMobile) {
    return (
      <div className={`h-dvh overflow-hidden flex flex-col yj-modern yj-workspace`}>
        {/* Mobile Header */}
        <header className="h-14 shrink-0 flex items-center justify-between gap-2 px-3 sm:px-4 border-b border-[var(--yj-border-subtle)] bg-[var(--yj-panel-bg)]">
          <div className="flex min-w-0 items-center gap-2">
            <Image src="/logo.svg" alt={t("common.appName")} width={30} height={30} />
            <span className="hidden whitespace-nowrap font-semibold text-fg-default sm:inline">{t("common.appName")}</span>
            {!publicResult && <ResearchUseBadge />}
          </div>
          <div className={publicResult ? 'flex min-w-0 items-center' : 'yj-mobile-actions flex shrink-0 items-center gap-2 max-[359px]:gap-1'}>
            {!narrowHeader && <BillingDisplay compact />}
            {extraTools}
            {publicResult && <ResearchUseBadge />}
            <AnnouncementButton /><SupportDialog />
            <button
              onClick={() => setMobileMenuOpen(!mobileMenuOpen)}
              className="grid place-items-center rounded-md p-2 text-fg-muted hover:bg-canvas-inset"
              aria-label={mobileMenuOpen ? t("common.closeMenu82baef") : t("common.openMenu065c3a")}
            >
              {mobileMenuOpen ? <X className="w-5 h-5" /> : <Menu className="w-5 h-5" />}
            </button>
          </div>
        </header>
        <AnnouncementBanners />
        {mobileMenuOpen && (
          <MobileNav
            currentSection={currentSection}
            onClose={() => setMobileMenuOpen(false)}
            tools={narrowHeader && <BillingDisplay compact onNavigate={() => setMobileMenuOpen(false)} />}
          />
        )}
        <main className={`flex min-h-0 flex-1 flex-col ${fixedTaskWorkspace ? 'overflow-hidden' : 'overflow-auto'}`}>{children}</main>
      </div>
    );
  }

  return (
    <div className="yj-modern h-dvh overflow-hidden flex yj-workspace text-fg-default">
      {/* Sidebar */}
      <SidebarNav
        collapsed={collapsed}
        onCollapsedChange={setCollapsed}
      />

      {/* Main Area */}
      <div className="flex-1 flex flex-col min-h-0 min-w-0">
        {/* Top Bar */}
        <header className="h-14 flex items-center justify-between px-5 border-b border-[var(--yj-border-subtle)] bg-[var(--yj-panel-bg)] shrink-0">
          {/* Left: Breadcrumbs */}
          <div className="flex-1 min-w-0">
            {breadcrumbs.length > 0 && <Breadcrumb items={localizeDisplay(breadcrumbs, t)} />}
          </div>

          {/* Right: Settings + About */}
          <div className="flex items-center gap-2 shrink-0">
            {publicResult && extraTools}<ResearchUseBadge /><BillingDisplay />
            {!publicResult && extraTools}
            <AnnouncementButton /><SupportDialog />
            {!publicResult && <Link
              href="/settings"
              className="p-2 rounded-md text-fg-muted hover:text-fg-default hover:bg-[var(--yj-panel-muted)] transition-colors"
              aria-label={t("common.systemSettingse976ea")}
            >
              <Settings className="w-5 h-5" />
            </Link>}
            {!publicResult && <Link
              href="/about"
              className="p-2 rounded-md text-fg-muted hover:text-fg-default hover:bg-[var(--yj-panel-muted)] transition-colors"
              aria-label={t("common.aboutbed172")}
            >
              <Info className="w-5 h-5" />
            </Link>}
            {!publicResult && <Link
              href="/privacy"
              className="p-2 rounded-md text-fg-muted hover:text-fg-default hover:bg-[var(--yj-panel-muted)] transition-colors"
              aria-label={t("common.privacyNotice9877b3")}
            >
              <Shield className="w-5 h-5" />
            </Link>}
          </div>
        </header>

        <AnnouncementBanners />
        {/* Main Content */}
        <main className={`flex min-h-0 flex-1 flex-col bg-[var(--yj-workspace-bg)] ${fixedTaskWorkspace ? 'overflow-hidden' : 'overflow-auto'}`}>

          {children}
        </main>
      </div>

    </div>
  );
}
