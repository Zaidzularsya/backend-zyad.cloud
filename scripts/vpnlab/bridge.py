"""Joins a TCP port to a unix socket, one process on each side of a network namespace.

  bridge.py listen-tcp  <addr:port> <socket>   TCP clients  -> unix socket
  bridge.py listen-unix <socket> <addr:port>   unix clients -> TCP server

The unix socket is a file, so it crosses the namespace border while the
namespace keeps having no route to anywhere.
"""
import asyncio
import os
import sys


def host_port(text):
    host, port = text.rsplit(":", 1)
    return host, int(port)


async def pump(reader, writer):
    try:
        while data := await reader.read(65536):
            writer.write(data)
            await writer.drain()
        if writer.can_write_eof():
            writer.write_eof()
    except (ConnectionError, OSError):
        writer.close()


async def main(mode, source, target):
    async def accept(reader, writer):
        try:
            if mode == "listen-tcp":
                up_reader, up_writer = await asyncio.open_unix_connection(target)
            else:
                up_reader, up_writer = await asyncio.open_connection(*host_port(target))
        except OSError as err:
            print("bridge:", target, err, file=sys.stderr, flush=True)
            writer.close()
            return
        await asyncio.gather(pump(reader, up_writer), pump(up_reader, writer))
        writer.close()
        up_writer.close()

    if mode == "listen-tcp":
        server = await asyncio.start_server(accept, *host_port(source))
    else:
        if os.path.exists(source):
            os.unlink(source)
        os.umask(0o177)
        server = await asyncio.start_unix_server(accept, source)
    async with server:
        await server.serve_forever()


if len(sys.argv) != 4 or sys.argv[1] not in ("listen-tcp", "listen-unix"):
    sys.exit(__doc__)
try:
    asyncio.run(main(*sys.argv[1:]))
except KeyboardInterrupt:
    pass
