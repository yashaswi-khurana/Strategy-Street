const INR_FORMATTER = new Intl.NumberFormat('en-IN', {
  minimumFractionDigits: 2,
  maximumFractionDigits: 2,
});

const INT_FORMATTER = new Intl.NumberFormat('en-IN', {
  maximumFractionDigits: 0,
});

export function isMissingMetric(
  value: number | null | undefined,
): value is null | undefined {
  return value === null || value === undefined || !Number.isFinite(value);
}

export function formatInr(value: number | null | undefined): string {
  if (isMissingMetric(value)) {
    return 'n/a';
  }
  const abs = INR_FORMATTER.format(Math.abs(value));
  return value < 0 ? `-₹${abs}` : `₹${abs}`;
}

export function formatPct(value: number | null | undefined): string {
  if (isMissingMetric(value)) {
    return 'n/a';
  }
  return `${value.toFixed(2)}%`;
}

export function formatRatio(value: number | null | undefined): string {
  if (isMissingMetric(value)) {
    return 'n/a';
  }
  return value.toFixed(2);
}

export function formatCount(value: number | null | undefined): string {
  if (isMissingMetric(value)) {
    return 'n/a';
  }
  return INT_FORMATTER.format(Math.round(value));
}
