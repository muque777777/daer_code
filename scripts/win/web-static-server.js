// 前端静态文件服务：node web-static-server.js [port] [root]
const http = require('http');
const fs = require('fs');
const path = require('path');

const port = Number(process.argv[2] || 8088);
const root = path.resolve(process.argv[3] || path.join(__dirname, '..', '..', '..', 'web-client'));

const mime = {
  '.html': 'text/html; charset=utf-8',
  '.js': 'text/javascript; charset=utf-8',
  '.css': 'text/css; charset=utf-8',
  '.json': 'application/json; charset=utf-8',
  '.png': 'image/png',
  '.jpg': 'image/jpeg',
  '.jpeg': 'image/jpeg',
  '.gif': 'image/gif',
  '.svg': 'image/svg+xml',
  '.ico': 'image/x-icon',
  '.mp3': 'audio/mpeg',
  '.wav': 'audio/wav',
  '.proto': 'text/plain; charset=utf-8',
  '.txt': 'text/plain; charset=utf-8'
};

const server = http.createServer((req, res) => {
  let urlPath;
  try {
    urlPath = decodeURIComponent(new URL(req.url, 'http://localhost').pathname);
  } catch (e) {
    res.writeHead(400);
    res.end('bad request');
    return;
  }
  if (urlPath.endsWith('/')) urlPath += 'index.html';
  const filePath = path.join(root, urlPath);
  if (!filePath.startsWith(root)) {
    res.writeHead(403);
    res.end('forbidden');
    return;
  }
  fs.stat(filePath, (err, st) => {
    if (err || !st.isFile()) {
      res.writeHead(404);
      res.end('not found');
      return;
    }
    res.writeHead(200, {
      'Content-Type': mime[path.extname(filePath).toLowerCase()] || 'application/octet-stream',
      'Cache-Control': 'no-cache',
      'Content-Length': st.size
    });
    const stream = fs.createReadStream(filePath);
    stream.on('error', () => res.destroy());
    res.on('error', () => stream.destroy());
    stream.pipe(res);
  });
});

server.on('clientError', (err, socket) => socket.destroy());
server.on('error', (err) => {
  console.error('server error:', err.message);
  process.exit(1);
});
process.on('uncaughtException', (err) => console.error('uncaught:', err.message));
process.on('unhandledRejection', (err) => console.error('unhandled rejection:', err && err.message));

server.listen(port, () => console.log(`web-client serving ${root} at http://127.0.0.1:${port}`));
