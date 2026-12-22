import { expect, it } from 'vitest';
import { locales } from '@/i18n/locales';
import { createTextTranslator } from '@/i18n/text';
import { downloadErrorText, missingOutputText } from './download-display';

const fields = [
  'vcf_raw',
  'vcf_raw_tbi',
  'mt_vcf',
  'mt_vcf_tbi',
  'snp_indel',
  'snv',
  'mt',
  'cnv_region',
  'cnv_gene',
  'mei',
  'upd',
  'roh',
  'qc_result',
  'str',
  'bam',
  'bai',
  'normalized_vcf',
  'normalized_vcf_tbi',
  'annotated_vcf',
  'annotated_vcf_tbi',
  'preprocessing',
  'sex_inference',
  'sex_explanation',
  'summary',
] as const;

it.each(locales)('localizes known missing-output notices and zip errors in %s', locale => {
  const t = createTextTranslator(locale);
  const sampleMessages = [
    'upd 未产生或未声明',
    'vcf_raw 未产生或未声明',
    'mt_vcf 未归档（旧版工作流未声明线粒体 VCF 时无法恢复原始文件）',
    'BAM 2 未归档或名称不唯一',
    'cnv_gene 不是受支持的结果文件',
    'roh 未归档或不可读取',
    'qc_result 文件为空或不可读取',
    'custom_output 未产生或未声明',
  ];

  for (const message of sampleMessages) {
    const rendered = missingOutputText(message, t);
    if (locale !== 'zh-CN') expect(rendered).not.toBe(message);
    if (locale === 'en' || locale === 'es-419') expect(rendered).not.toMatch(/[\u4e00-\u9fff]/);
  }

  for (const field of fields) {
    const rendered = missingOutputText(`${field} 未产生或未声明`, t);
    expect(rendered).toContain(t(`downloadDisplay.fields.${field}`));
    if (locale === 'en' || locale === 'es-419') expect(rendered).not.toMatch(/[\u4e00-\u9fff]/);
  }

  expect(missingOutputText('custom_output 未产生或未声明', t)).toContain('custom_output');
  expect(missingOutputText('patient-defined output note', t)).toBe('patient-defined output note');

  const rawError = '原始结果打包失败，请重试；未扣除积分';
  const localError = '本地结果打包失败，请确认文件可读、未被修改且缓存空间充足后重试';
  expect(downloadErrorText(rawError, t)).toBe(t('downloadDisplay.errors.rawZipFailed'));
  expect(downloadErrorText(localError, t)).toBe(t('downloadDisplay.errors.localZipFailed'));
  expect(downloadErrorText('ZIP build failed', t)).toBe('ZIP build failed');
});
