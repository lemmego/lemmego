// Package repos holds the queries worth a name. They run through
// orm.Model[T](), whose connection — or transaction — comes from the context
// each method is given: a request's c, a job's ctx, the ctx orm.Transaction
// hands its function. So a repository needs no handle, and a method called
// inside orm.Transaction joins the transaction with no tx parameter.
//
// A query used once can stay in its handler as orm.Model[T]() with c;
// `lemmego gen repo <Model>` scaffolds a repository when it is worth one.
package repos
