import type { ToolCallState } from '@/features/chat/types'

export interface UnifiedFileDemoGroup {
  tool: string
  cases: Array<{ title: string; toolCall: ToolCallState }>
}

export function createUnifiedFileDemoGroups(
  call: (
    name: string,
    args: ToolCallState['args'],
    result?: unknown,
    meta?: ToolCallState['meta']
  ) => ToolCallState
): UnifiedFileDemoGroup[] {
  return [
    {
      tool: 'Copy',
      cases: [
        {
          title: '从会话附件复制到工作区',
          toolCall: call(
            'Copy',
            { source: 'attachment:/n12/1', dest: '/workspace/data.xlsx' },
            {
              source: 'attachment:/n12/1',
              dest: '/workspace/data.xlsx',
              new: 1,
              updated: 0,
              unchanged: 0,
              details: '/workspace/data.xlsx',
            }
          ),
        },
        {
          title: '工作区目录复制到文件空间（进行中）',
          toolCall: call(
            'Copy',
            { source: '/workspace/dist', dest: 'space:/Projects/web/dist' },
            undefined,
            { progress: { done: 4, total: 10, bytes: 2_400_000, total_bytes: 5_000_000 } }
          ),
        },
      ],
    },
    {
      tool: 'Move',
      cases: [
        {
          title: '文件空间重命名 / 归档',
          toolCall: call(
            'Move',
            { source: 'space:/Uploads/部署指南/report.md', dest: 'space:/Documents/report.md' },
            {
              source: 'space:/Uploads/部署指南/report.md',
              dest: 'space:/Documents/report.md',
              moved_files: 1,
              is_dir: false,
            }
          ),
        },
        {
          title: '移动目录',
          toolCall: call(
            'Move',
            { source: 'space:/Projects/draft', dest: 'space:/Projects/v2' },
            {
              source: 'space:/Projects/draft',
              dest: 'space:/Projects/v2',
              moved_files: 6,
              is_dir: true,
            }
          ),
        },
      ],
    },
    {
      tool: 'Delete',
      cases: [
        {
          title: '删除单个文件',
          toolCall: call(
            'Delete',
            { file_path: '/workspace/tmp/scratch.log' },
            'File deleted successfully: /workspace/tmp/scratch.log'
          ),
        },
        {
          title: '递归删除文件空间目录',
          toolCall: call(
            'Delete',
            { file_path: 'space:/Downloads/old-export', recursive: true },
            'Directory deleted successfully: space:/Downloads/old-export (4 files)'
          ),
        },
      ],
    },
    {
      tool: 'FileInfo',
      cases: [
        {
          title: '查看文件空间元数据',
          toolCall: call(
            'FileInfo',
            { path: 'space:/Documents/report.md' },
            {
              path: 'space:/Documents/report.md',
              file_id: 'f_01JXYZ',
              size: 14820,
              content_type: 'text/markdown',
              mod_time: '2026-12-18T06:30:00Z',
            }
          ),
        },
      ],
    },
    {
      // Retired tool kept read-only for legacy historical session replay compatibility.
      tool: 'FileDownloadLink',
      cases: [
        {
          title: '历史兼容：生成临时下载链接（已退役）',
          toolCall: call(
            'FileDownloadLink',
            { path: 'space:/Documents/report.md' },
            {
              path: 'space:/Documents/report.md',
              url: 'https://oss.mochy.example.test/u/demo/o/report?X-Amz-Expires=3600',
              expires_in: 3600,
            }
          ),
        },
      ],
    },
  ]
}
