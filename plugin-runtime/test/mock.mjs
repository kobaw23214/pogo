import http from 'node:http'
import { strict as assert } from 'node:assert'
http
  .createServer(async (req, res) => {
    const chunks = []
    for await (const chunk of req) chunks.push(chunk)
    const body = Buffer.concat(chunks)
    res.setHeader('content-type', 'application/json')
    try {
      if (req.url === '/v1/chat/completions') {
        assert.equal(req.headers.authorization, 'Bearer dummy-vision-authorization')
        const {
          messages: [{ content }],
        } = JSON.parse(body)
        const images = content.filter((item) => item.type === 'image_url')
        assert.ok(
          images.length > 0 && images.every((i) => i.image_url.url.startsWith('data:image/jpeg;base64,/9j/')),
        )
        res.end(
          JSON.stringify({ choices: [{ message: { content: '{"answer":"mock vision accepted frames"}' } }] }),
        )
      } else if (req.url === '/v1/audio/transcriptions') {
        assert.equal(req.headers.authorization, 'Bearer dummy-asr-authorization')
        assert.ok(req.headers['content-type'].includes('multipart/form-data'))
        assert.ok(body.includes('RIFF'))
        res.end(
          JSON.stringify({
            text: 'mock transcript',
            segments: [{ start: 0, end: 1, text: 'mock transcript' }],
          }),
        )
      } else throw new Error('unexpected endpoint')
    } catch (error) {
      console.error(error.message)
      res.writeHead(400).end('invalid test request')
    }
  })
  .listen(8999)
