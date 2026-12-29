export interface CloudFile {
  id: string
  file_id?: string
  session_tree?: string
  session_title?: string
  session_version?: number
  name: string
  path: string
  is_dir: boolean
  size: number
  content_type: string
  created_at: string
  entry_token?: string
  version?: number
  preview_kind?: string
  previewable?: boolean
}

export interface MoveFolderResponse {
  path: string
  moved_count: number
  folder: CloudFile
}

export interface DeleteImpact {
  affected_files: number
  session_count: number
  total_refs: number
  sibling_copies: number
  impact_token: string
}

export interface FileReference {
  tree_id: string
  branch_id: string
  title: string
  node_id: string
  created_at: string
}

export interface SaveAttachmentRequest {
  branch_id: string
  ref: string
  dest_path: string
  conflict?: 'rename'
}

export interface CloudFileListResponse {
  files: CloudFile[]
  total: number
  limit: number
  offset: number
  current_path: string
}

export interface ResolveCloudSpacePathsResponse {
  files: Record<string, CloudFile>
}

export interface DownloadUrlResponse {
  url: string
  expires_in: number
  mode?: 'direct' | 'proxy' | (string & {})
  size?: number
  content_type?: string
}

export interface CloudSpaceCommitRequest {
  object_ids: string[]
}

export interface CloudSpaceCommitResponse {
  files: CloudFile[]
}

export interface UploadPlanFile {
  rel: string
  size: number
  md5?: string
  sha256?: string
  content_type?: string
}

export type UploadPlanStatus = 'upload' | 'unchanged' | 'rejected'

export interface UploadPlanEntry {
  rel: string
  status: UploadPlanStatus
  s3_key?: string
  object_id?: string
  upload_url?: string
  headers?: Record<string, string>
  mode?: 'direct' | 'proxy' | (string & {})
  content_type?: string
  error?: string
}

export interface UploadPlanResponse {
  files: UploadPlanEntry[]
  expires_in: number
}
