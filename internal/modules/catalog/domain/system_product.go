package domain

// Produk sistem di katalog platform: isinya boleh diubah, tetapi SKU, status aktif, dan keberadaannya
// dijaga karena akses workspace dibaca lewat SKU ini.
const (
	SKUBaseTenant   = "BASE-TENANT"
	SKUBaseCustomer = "BASE-CUSTOMER"
)
