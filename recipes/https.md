# A public address with HTTPS

**Caddy** in front of your program. It gets the certificate and renews it by itself.

**Use it when** people or other programs reach your service over the internet.

**Not when** only you use it. An SSH tunnel, as in the main README, opens nothing to the world.

## The whole configuration

```
notes.example.com {
	reverse_proxy 127.0.0.1:8080
}
```

You need a domain that points to the server, and [ports 80 and 443 open](https://caddyserver.com/docs/automatic-https).
Keep Caddy's data folder: the certificates live there.

## What it costs

A second program. Built from source it was 78 MB on disk and used about 52 MB of memory after a few requests, more than the starter itself.

## Tested

With `localhost` and a certificate that Caddy made for itself: requests with the token went through over HTTPS, and plain HTTP was redirected.
**Not tested:** a real domain with a public certificate.

The starter has one shared token and no limit on wrong guesses. Its random 32 characters are not guessable in practice, but add real accounts before you let strangers in.

## Switch when

- You already run nginx or a cloud load balancer: use that.
