import SparkMD5 from 'spark-md5'
import { createSha256Hasher, digestSha256Buffer, readBlobBuffer } from '@/shared/lib/sha256'

const CHUNK = 4 << 20

/**
 * Computes hex MD5 and SHA-256 in a single chunked pass so large files are
 * never read twice or buffered whole in memory, while preserving the WebCrypto
 * fast path with pure-JS fallback for single-chunk files.
 */
export async function hashFile(file: Blob): Promise<{ md5: string; sha256: string }> {
  const spark = new SparkMD5.ArrayBuffer()
  if (file.size <= CHUNK) {
    const buffer = file.size > 0 ? await readBlobBuffer(file) : new ArrayBuffer(0)
    if (buffer.byteLength > 0) spark.append(buffer)
    return {
      md5: spark.end(),
      sha256: await digestSha256Buffer(buffer),
    }
  }
  const sha = createSha256Hasher()
  for (let offset = 0; offset < file.size; offset += CHUNK) {
    const buffer = await readBlobBuffer(file.slice(offset, offset + CHUNK))
    spark.append(buffer)
    sha.update(new Uint8Array(buffer))
  }
  return {
    md5: spark.end(),
    sha256: sha.digest(),
  }
}
