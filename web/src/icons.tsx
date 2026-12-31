import type { ReactNode } from 'react'

const paths = {
  search: <><circle cx="7" cy="7" r="4.5" /><path d="M10.5 10.5 14 14" /></>,
  filter: <path d="M2 3h12L9.5 8.5V13l-3 1.5v-6z" />,
  columns: <><rect x="2" y="3" width="12" height="10" rx="1" /><path d="M6 3v10M10 3v10" /></>,
  more: <><circle cx="8" cy="3.5" r=".9" /><circle cx="8" cy="8" r=".9" /><circle cx="8" cy="12.5" r=".9" /></>,
  pin: <path d="M6 2h4l-.5 4.5L12 9H4l2.5-2.5zM8 9v5" />,
  hide: <><path d="M2 8s2-4 6-4 6 4 6 4-2 4-6 4-6-4-6-4z" /><path d="m3 13 10-10" /></>,
  up: <path d="M8 13V3M4 7l4-4 4 4" />,
  down: <path d="M8 3v10M4 9l4 4 4-4" />,
  left: <path d="M13 8H3M7 4 3 8l4 4" />,
  right: <path d="M3 8h10M9 4l4 4-4 4" />,
  fit: <path d="M2 3v10M14 3v10M4.5 8h7M6.5 6l-2 2 2 2M9.5 6l2 2-2 2" />,
  chevron: <path d="m4 6 4 4 4-4" />,
  next: <path d="m6 4 4 4-4 4" />,
  prev: <path d="m10 4-4 4 4 4" />,
  last: <path d="m4 4 4 4-4 4M12 4v8" />,
  first: <path d="m12 4-4 4 4 4M4 4v8" />,
  open: <path d="M9 3h4v4M13 3 8.5 7.5M7 4H3v9h9V9" />,
  table: <><rect x="2" y="3" width="12" height="10" rx="1" /><path d="M2 6.5h12M2 10h12M6.5 6.5V13" /></>,
  card: <><rect x="2" y="2.5" width="5" height="5" rx="1" /><rect x="9" y="2.5" width="5" height="5" rx="1" /><rect x="2" y="9" width="5" height="4.5" rx="1" /><rect x="9" y="9" width="5" height="4.5" rx="1" /></>,
  wbs: <path d="M2 4h6M5 8h6M8 12h6" strokeWidth="2.4" />,
  pivot: <><rect x="2" y="3" width="12" height="10" rx="1" /><path d="M2 6.5h12M6 3v10M10.5 8.5v2.5h-2" /></>,
  view: <path d="M2 4h12M2 8h12M2 12h12" />,
  check: <path d="m3 8.5 3 3 7-7" />,
  save: <><path d="M3 2.5h8l2.5 2.5v8.5h-11V3z" /><path d="M5 2.5v4h5v-4M5 13.5V9.5h6v4" /></>,
  close: <path d="m4 4 8 8M12 4l-8 8" />,
  bell: <path d="M8 2a4 4 0 0 0-4 4c0 3.5-1.5 5-1.5 5h11S12 9.5 12 6a4 4 0 0 0-4-4zM6.6 13.5a1.6 1.6 0 0 0 2.8 0" />,
  dropper: <path d="m8.5 4.5 3 3M9.5 5.5 3.5 11.5 2.5 13.5l2-1 6-6M10 6l2.5-2.5a1.4 1.4 0 0 0-2-2L8 4" />,
  copy: <><rect x="5" y="5" width="8.5" height="8.5" rx="1" /><path d="M3 11V3h8" /></>,
} satisfies Record<string, ReactNode>

export type IconName = keyof typeof paths
export const Icon = ({ name }: { name: IconName }) => <svg className="ico" viewBox="0 0 16 16" aria-hidden="true">{paths[name]}</svg>
