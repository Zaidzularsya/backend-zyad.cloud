-- Alamat VPN tidak pernah dipakai ulang: sequence hanya maju. OpenVPN 198.18.0.0/18, WireGuard 198.18.64.0/18;
-- nilai 1..9 dicadangkan (hub di .1), maksimum 16382 menjaga alamat tetap di dalam /18.
CREATE SEQUENCE mikrotik_vpn_openvpn_seq   MINVALUE 10 MAXVALUE 16382 NO CYCLE;
CREATE SEQUENCE mikrotik_vpn_wireguard_seq MINVALUE 10 MAXVALUE 16382 NO CYCLE;

-- Directory tanpa RLS (pola public_links): agent hub membaca peer lintas tenant. Setiap query per tenant
-- tetap wajib memfilter organization_id secara eksplisit.
CREATE TABLE mikrotik_router_vpns (
	router_id uuid PRIMARY KEY,
	organization_id uuid NOT NULL,
	protocol varchar(10) NOT NULL CHECK (protocol IN ('openvpn', 'wireguard')),
	address inet NOT NULL UNIQUE,
	peer_name varchar(40) NOT NULL UNIQUE,
	password_sha256 char(64),
	wg_public_key varchar(44) UNIQUE,
	connected boolean NOT NULL DEFAULT false,
	status_at timestamp without time zone,
	last_seen_at timestamp without time zone,
	last_connected_at timestamp without time zone,
	revoked_at timestamp without time zone,
	created_at timestamp without time zone NOT NULL DEFAULT now(),
	updated_at timestamp without time zone NOT NULL DEFAULT now(),
	CHECK ((protocol = 'openvpn') = (password_sha256 IS NOT NULL)),
	CHECK ((protocol = 'wireguard') = (wg_public_key IS NOT NULL)),
	FOREIGN KEY (organization_id, router_id) REFERENCES mikrotik_routers(organization_id, id) ON DELETE CASCADE
);
