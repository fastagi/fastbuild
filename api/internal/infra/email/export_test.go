package email

// NewServiceWith exposes the constructor that takes an explicit transport and queue to the
// external tests, which need the PostgreSQL helpers of a package that imports this one.
var NewServiceWith = newService
