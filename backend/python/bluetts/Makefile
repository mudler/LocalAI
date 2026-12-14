# BlueTTS v3 Python gRPC backend build.
.DEFAULT_GOAL := install
.PHONY: install run test protogen-clean clean
install:
	bash install.sh
run: install
	bash run.sh

test: install
	bash test.sh

protogen-clean:
	$(RM) backend_pb2_grpc.py backend_pb2.py
clean: protogen-clean
	rm -rf venv __pycache__
