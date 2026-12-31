JozmozDNS 2.8.2 for Linux x86-64

Check the archive against the SHA-256 checksum before extraction. Run the
following command from the extracted directory on a systemd host. Replace
the example domain and email with your own.

sudo env JOZMOZDNS_DOMAIN=dns.example.com JOZMOZDNS_EMAIL=you@example.com bash install.sh

The executable is included. DNS and internet access are still required for
Let's Encrypt. Point the domain at this server and open TCP port 80 for ACME.
Open only the listeners you use. DNS uses 53/UDP and 53/TCP, DoT uses 853/TCP,
and the sample configuration uses 9443/TCP for DoH.

Back up /opt/JozmozDNS including the database and master.key before reinstalling.
Confirming FRESH archives and replaces an existing installation. Save the login
URL and credentials privately. The login path is /<admin-path>/login on the
printed panel port. Use jmdns for local management.

https://github.com/jozmoz/HyperDNS/blob/main/docs/TUTORIAL.md
https://github.com/jozmoz/HyperDNS/blob/main/docs/TUTORIAL.fa.md
