import { crc32 } from 'node:zlib'

// Minimal stored entries, so test archives need neither a shell nor zip.
export function zip(entries) {
  const local = [],
    central = []
  let offset = 0
  for (const [name, data, mode = 0o100644] of entries) {
    const path = Buffer.from(name)
    const bytes = Buffer.from(data)
    const entry = Buffer.alloc(30)
    entry.writeUInt32LE(0x04034b50)
    entry.writeUInt16LE(20, 4)
    entry.writeUInt16LE(0x800, 6)
    entry.writeUInt32LE(crc32(bytes), 14)
    entry.writeUInt32LE(bytes.length, 18)
    entry.writeUInt32LE(bytes.length, 22)
    entry.writeUInt16LE(path.length, 26)
    const index = Buffer.alloc(46)
    index.writeUInt32LE(0x02014b50)
    index.writeUInt16LE(0x0314, 4)
    entry.copy(index, 6, 4, 30)
    index.writeUInt32LE(mode * 65536, 38)
    index.writeUInt32LE(offset, 42)
    local.push(entry, path, bytes)
    central.push(index, path)
    offset += entry.length + path.length + bytes.length
  }
  const end = Buffer.alloc(22)
  end.writeUInt32LE(0x06054b50)
  end.writeUInt16LE(entries.length, 8)
  end.writeUInt16LE(entries.length, 10)
  end.writeUInt32LE(Buffer.concat(central).length, 12)
  end.writeUInt32LE(offset, 16)
  return Buffer.concat([...local, ...central, end]).toString('base64')
}
