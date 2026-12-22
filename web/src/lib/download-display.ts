import type { TextTranslator } from '@/i18n/text';

const KNOWN_FIELDS = new Set([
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
]);

const MISSING_PATTERNS: Record<string, string> = {
  '未产生或未声明': 'notProduced',
  '不是受支持的结果文件': 'unsupportedFile',
  '未归档或不可读取': 'notArchivedOrUnreadable',
  '文件为空或不可读取': 'emptyOrUnreadable',
};

const ZIP_ERRORS: Record<string, string> = {
  '原始结果打包失败，请重试；未扣除积分': 'rawZipFailed',
  '本地结果打包失败，请确认文件可读、未被修改且缓存空间充足后重试': 'localZipFailed',
};

function fieldLabel(field: string, t: TextTranslator): string {
  return KNOWN_FIELDS.has(field) ? t(`downloadDisplay.fields.${field}`) : field;
}

/** Localize known system-generated missing-output notices; leave unknown text verbatim. */
export function missingOutputText(message: string, t: TextTranslator): string {
  if (message === 'mt_vcf 未归档（旧版工作流未声明线粒体 VCF 时无法恢复原始文件）') {
    return t('downloadDisplay.missing.mtVcfLegacy', { p0: fieldLabel('mt_vcf', t) });
  }
  const bamMatch = /^BAM (\d+) 未归档或名称不唯一$/.exec(message);
  if (bamMatch) {
    return t('downloadDisplay.missing.bamMissing', { p0: bamMatch[1] });
  }
  const fieldMatch = /^([a-z_]+) (未产生或未声明|不是受支持的结果文件|未归档或不可读取|文件为空或不可读取)$/.exec(message);
  if (fieldMatch) {
    const reasonKey = Object.hasOwn(MISSING_PATTERNS, fieldMatch[2]) ? MISSING_PATTERNS[fieldMatch[2]] : undefined;
    if (reasonKey) {
      return t(`downloadDisplay.missing.${reasonKey}`, { p0: fieldLabel(fieldMatch[1], t) });
    }
  }
  return message;
}

/** Localize known ZIP packaging error messages; leave unknown text verbatim. */
export function downloadErrorText(message: string, t: TextTranslator): string {
  const key = Object.hasOwn(ZIP_ERRORS, message) ? ZIP_ERRORS[message] : undefined;
  return key ? t(`downloadDisplay.errors.${key}`) : message;
}
