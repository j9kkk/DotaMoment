import { cn } from '../utils/cn';

interface KdaTextProps {
  kills?: number | null;
  deaths?: number | null;
  assists?: number | null;
  kda?: string | null;
  className?: string;
}

export function KdaText({ kills, deaths, assists, kda, className }: KdaTextProps) {
  let k: number | string | null = typeof kills === 'number' ? kills : null;
  let d: number | string | null = typeof deaths === 'number' ? deaths : null;
  let a: number | string | null = typeof assists === 'number' ? assists : null;

  if (k === null && d === null && a === null && kda) {
    const parts = kda
      .split('/')
      .map((s) => s.trim())
      .filter(Boolean);
    if (parts.length === 3) {
      [k, d, a] = parts;
    } else {
      return <span className={cn('kda mono', className)}>{kda}</span>;
    }
  }

  if (k === null && d === null && a === null) return null;

  return (
    <span className={cn('kda mono', className)}>
      <span className="k">{k ?? 0}</span>
      <span className="sep">/</span>
      <span className="d">{d ?? 0}</span>
      <span className="sep">/</span>
      <span className="a">{a ?? 0}</span>
    </span>
  );
}
